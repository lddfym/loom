"""Browser regression test. Pass the unpacked release directory as argv[1]."""

import json
import os
import secrets
import shutil
import socket
import subprocess
import sys
import time
from contextlib import ExitStack
from pathlib import Path
from tempfile import TemporaryDirectory

from playwright.sync_api import expect, sync_playwright


def free_ports():
    with ExitStack() as stack:
        ports = [stack.enter_context(socket.socket()) for _ in range(4)]
        for sock in ports:
            sock.bind(("127.0.0.1", 0))
        return [sock.getsockname()[1] for sock in ports]


def launch(stack, args, env, port=None):
    proc = stack.enter_context(subprocess.Popen(args, env=env))
    stack.callback(proc.terminate)
    if port:
        for _ in range(150):
            if proc.poll() is not None:
                raise RuntimeError(f"{args[0]} exited during startup")
            try:
                socket.create_connection(("127.0.0.1", port), 0.1).close()
                return
            except OSError:
                time.sleep(0.05)
        raise TimeoutError(args[0])


def run(release):
    with ExitStack() as stack:
        tmp = Path(stack.enter_context(TemporaryDirectory(dir="/tmp")))
        tmp.chmod(0o711)  # Nginx workers only need to read the public files.
        (tmp / "logs").mkdir()
        home = tmp / "private"
        home.mkdir(mode=0o700)
        (home / "alias").symlink_to(home, target_is_directory=True)
        shutil.copytree(release / "web", tmp / "web")
        (tmp / "web").chmod(0o755)
        for path in (tmp / "web").iterdir():
            path.chmod(0o644)
        server, storage, front, runtime = free_ports()
        origin = f"http://127.0.0.1:{front}"
        conf = (release / "nginx.conf").read_text()
        for old, new in [(7331, server), (7332, storage), (8555, front)]:
            conf = conf.replace(f":{old}", f":{new}")
        (tmp / "nginx.conf").write_text(conf)
        # Simulate a streaming CLI, including the native discovery response.
        fake = home / "fake"
        fake.write_text("""#!/bin/sh
while IFS= read -r line; do
  case "$line" in
    *'"request_id":"inventory"'*)
      echo '{"response":{"request_id":"inventory","response":{"models":[{"value":"default","resolvedModel":"Native Demo","supportedEffortLevels":["low","high"]},{"value":"demo","supportedEffortLevels":["low","high"]}]}}}' ;;
    *'"subtype":"initialize"'*)
      echo '{"type":"control_response","response":{"subtype":"success","request_id":"loom-init","response":{}}}' ;;
    *'"type":"user"'*)
      echo '{"type":"system","subtype":"init","session_id":"fake-1"}'
      case "$line" in *SLOW*) sleep 6 ;; esac
      echo '{"type":"assistant","message":{"id":"msg","role":"assistant","content":[{"type":"text","text":"demo reply"}]}}'
      echo '{"type":"result","subtype":"success","session_id":"fake-1","result":"demo reply","num_turns":1,"usage":{"input_tokens":3,"output_tokens":4}}' ;;
  esac
done
""")
        fake.chmod(0o700)
        token = secrets.token_hex(32)
        env = {"PATH": "/usr/bin:/bin", "HOME": str(home)}
        shared = dict(env, LOOM_STORAGE_TOKEN=secrets.token_hex(32))
        binary = release / "bin"
        launch(
            stack,
            [binary / "loom-storage", "--dir", home / "storage", "--listen", f"127.0.0.1:{storage}"],
            dict(shared, LOOM_WEB_ORIGIN=origin),
            storage,
        )
        launch(
            stack,
            [
                binary / "loom-server",
                "--home",
                home / "server",
                "--origin",
                origin,
                "--host",
                "127.0.0.1",
                "--port",
                str(server),
            ],
            dict(
                shared,
                LOOM_REVIEW="1",
                LOOM_STORAGE_URL=f"http://127.0.0.1:{storage}",
                LOOM_STORAGE_SAME_ORIGIN="1",
                LOOM_RUNTIME_TOKENS=json.dumps({"dev": token}),
                LOOM_RUNTIME_LISTEN=f"127.0.0.1:{runtime}",
            ),
            server,
        )
        launch(
            stack,
            [
                binary / "loom-runtime",
                "--name",
                "dev",
                "--server",
                f"ws://127.0.0.1:{runtime}",
                "--home",
                home / "runtime",
                "--root",
                home,
                "--harness",
                "claude",
            ],
            dict(env, LOOM_RUNTIME_TOKEN=token, LOOM_CLAUDE_BIN=str(fake)),
        )
        launch(
            stack,
            [
                os.environ.get("NGINX") or shutil.which("nginx") or "nginx",
                "-p",
                str(tmp) + "/",
                "-e",
                "stderr",
                "-c",
                "nginx.conf",
                "-g",
                "daemon off;",
            ],
            env,
            front,
        )
        browser = stack.enter_context(sync_playwright()).chromium.launch(args=["--no-proxy-server"])
        stack.callback(browser.close)
        page = browser.new_page()
        page.context.grant_permissions(["clipboard-write","clipboard-read"], origin=origin)
        page.set_default_timeout(4000)
        errors = []
        page.on("pageerror", lambda exc: errors.append(exc.stack))
        page.goto(origin)
        page.fill("#password", (home / "server/web.password").read_text().strip())
        page.click("#login button")
        page.wait_for_selector("#new")
        try:
            empty_workspace(page, home)
            check(page, home)
            page.click("#logout")
            page.wait_for_url("**/login.html")
            page.wait_for_selector("#password")
            link = subprocess.check_output(
                [sys.executable, binary / "review-link.py", home / "server", origin], text=True
            ).strip()
            page.goto(link)
            page.wait_for_selector("#new")
            assert "review=" not in page.url
            page.reload()
            page.wait_for_selector("#new")
            page.goto(origin + "/login.html")
            page.wait_for_selector("#new")
            page.click("#logout")
            page.wait_for_selector("#password")
            page.goto(link)
            expect(page.locator("#loginError")).to_contain_text("已使用")
            print("Review login, refresh, return, logout and replay protection OK")
        except Exception:
            print(errors, page.locator("#error,#newError,#editError").all_text_contents())
            raise
        assert not errors, errors


def check_tabs(p):
    tabs = p.locator("#tabs")
    expect(tabs.get_by_text("全局助手", exact=True)).to_be_in_viewport(ratio=1)
    assert tabs.evaluate("el => el.scrollHeight <= el.clientHeight && el.scrollWidth <= el.clientWidth")


def empty_workspace(p, home):
    click = p.click

    def remove_session():
        p.once("dialog", lambda d: d.accept())
        click("#delete")
        expect(p.locator("#sessions button")).to_have_count(0)
        expect(p.locator("#delete")).to_be_hidden()

    expect(p.locator("#cwd .dir-link")).to_have_text(str(home))
    expect(p.locator("#usage")).to_be_hidden()
    click("#prompts button:first-child")
    expect(p.locator("#text")).not_to_have_value("")
    expect(p.locator("#sessions button")).to_have_count(0)
    p.fill("#text", "")
    click("#team")
    expect(p.locator(".panel")).to_be_hidden()
    click("#team")
    expect(p.locator(".panel")).to_be_visible()
    click("#link")
    p.fill("#attachmentURL", "https://example.test/input")
    click("#unlink")
    expect(p.locator("#attachmentURL")).to_be_hidden()
    expect(p.locator("#attachmentURL")).to_have_value("")
    with p.expect_file_chooser() as chooser:
        click("#attach")
    chooser.value.set_files([{"name": name, "mimeType":"text/plain", "buffer": b"a"} for name in ("a.txt", "b.txt")])
    p.get_by_role("button", name="移除 a.txt").click()
    expect(p.locator(".file")).to_have_count(1)
    p.get_by_role("button", name="移除 b.txt").click()
    expect(p.locator("#fileList")).to_be_hidden()
    expect(p.locator("#apply")).to_be_enabled()
    expect(p.locator("#tool option:checked")).to_contain_text("默认 · claude")
    expect(p.locator("#model")).to_have_value("")
    expect(p.locator("#modelSummary")).to_contain_text("Native Demo（default） · Harness")
    expect(p.locator("#modelSummary")).to_contain_text("思考强度 · 工具未上报默认值")
    expect(p.locator("#host")).to_contain_text("空闲回收 10m")
    expect(p.locator("#modelPicker option:checked")).to_have_text("可选模型 · 2")
    p.select_option("#modelPicker", "demo")
    expect(p.locator("#model")).to_have_value("demo")
    p.select_option("#modelPicker", label="使用默认模型")
    expect(p.locator("#model")).to_have_value("")
    click("#sources summary")
    expect(p.locator("#modelSummary")).to_be_visible()
    click("#sources summary")
    click("#new")
    expect(p.locator("#initialTool option:checked")).to_contain_text("dev")
    expect(p.locator("#newDefaults")).to_contain_text("Native Demo")
    expect(p.locator("#pathPreview")).to_contain_text(str(home))
    p.fill("#path","src")
    expect(p.locator("#pathPreview")).to_contain_text(str(home / "src"))
    p.fill("#path",".")
    click("#back")
    p.fill("#model", "unknown")
    expect(p.locator("#effort")).to_be_hidden()
    p.fill("#model", "")
    expect(p.locator("#effort")).to_be_visible()
    click("#addAgent")
    expect(p.locator("#memberProvider option:checked")).to_contain_text("dev")
    expect(p.locator("#harness option:checked")).to_contain_text("claude")
    expect(p.locator("#memberModelSummary")).to_contain_text("Native Demo")
    click("#dismiss")
    expect(p.locator("#sessions button")).to_have_count(0)
    p.select_option("#workflow", "none")
    p.select_option("#tool", "claude")
    p.fill("#model", "demo")
    p.select_option("#effort", "high")
    click("#library")
    expect(p.locator("#save")).to_be_in_viewport()
    check_tabs(p)
    expect(p.locator("#profileModelSummary")).to_contain_text("Native Demo")
    click("#dismiss")
    p.fill("#text", "retry prompt")
    p.route("**/api/ask", lambda route: route.fulfill(status=400, body="test failure"), times=1)
    click("#send")
    expect(p.locator("#error")).to_contain_text("test failure")
    expect(p.locator("#text")).to_have_value("retry prompt")
    click("#send")
    expect(p.locator("#messages")).to_contain_text("demo reply")
    expect(p.locator("#sessions button")).to_have_count(1)
    p.select_option("#delivery", "post")
    p.fill("#text", "@main notice only")
    click("#send")
    notice = p.locator("#messages article").filter(has_text="notice only")
    expect(notice).to_have_count(1)
    expect(notice.locator(".receipt")).to_have_count(0)
    notice.locator(".body span[data-block]").last.evaluate("""el => {
      const r=document.createRange(), t=el.firstChild, i=t.data.indexOf("only");
      r.setStart(t,i);r.setEnd(t,i+4);
      window.getSelection().removeAllRanges(); window.getSelection().addRange(r);
    }""")
    notice.locator(".by button").first.click()
    assert ":1:8:12]]" in p.input_value("#text"), p.input_value("#text")
    p.fill("#text","")
    p.select_option("#trace", ":human")
    expect(p.locator("#messages")).to_contain_text("暂时没有发给我的消息")
    p.select_option("#trace", "")
    p.reload()
    expect(p.locator("#workflow")).to_have_value("none")
    expect(p.locator("#tool")).to_have_value("claude")
    expect(p.locator("#effort")).to_have_value("high")
    expect(p.locator("#model")).to_have_value("demo")
    remove_session()

    p.set_viewport_size({"width": 375, "height": 650})
    click("#menu")
    click("#library")
    check_tabs(p)
    expect(p.locator("#save")).to_be_in_viewport()
    click("#dismiss")
    click("#team")
    click("#apply")
    expect(p.locator("#feedback")).to_contain_text("已创建")
    click("#close")
    click(".sessionBadge")
    expect(p.locator("#save")).to_be_in_viewport()
    click("#dismiss")
    remove_session()
    p.set_viewport_size({"width": 1280, "height": 760})
    click("#addAgent")
    p.fill("#memberName", "peer")
    click("#save")
    expect(p.locator("#count")).to_have_text("2")
    click('[aria-label="编辑 peer"]')
    p.fill("#agentTags", "review")
    click("#save")
    expect(p.locator("#sessions")).to_contain_text("#review")
    remove_session()
    print("First send retry, initial settings, mobile view and invitation OK")


def check(p, home):
    click, fill = p.click, p.fill
    fill("#text", "keep draft")
    click("#new")
    click("#back")
    click("#new")
    fill("#name", "browser test")
    click("#newForm .primary")
    expect(p.locator("#title")).to_have_text("browser test")
    expect(p.locator("#text")).to_have_value("keep draft")
    click("#addAgent")
    fill("#memberName", "reviewer")
    fill("#memberCwd", "alias")
    expect(p.locator("#memberCwdPreview")).to_contain_text(str(home/"alias"))
    click("#save")
    expect(p.locator("#count")).to_have_text("2")
    expect(p.locator(".shared-dir")).to_have_count(0)
    click("#editTeam")
    fill("#tags", "sample")
    click("#save")
    expect(p.locator("#sessions")).to_contain_text("#sample")
    click(".sessionBadge")
    fill("#acceptance", "working")
    p.select_option("#owner", "main")
    click("#save")
    expect(p.locator("#sessionBar")).to_contain_text("@main")
    p.select_option("#tool", "claude")
    fill("#model", "demo")
    p.select_option("#effort", "high")
    click("#apply")
    expect(p.locator("#feedback")).to_contain_text("已保存")
    p.once("dialog", lambda dialog: dialog.dismiss())
    click("#sample")
    expect(p.locator("#text")).to_have_value("keep draft")
    p.once("dialog", lambda dialog: dialog.accept())
    click("#sample")
    click("#send")
    expect(p.locator("#messages .body").get_by_text("demo reply")).to_have_count(2)
    expect(p.locator(".shared-dir")).to_have_count(2)
    expect(p.locator(".agent-dir .dir-link")).to_have_text([str(home),str(home)])
    expect(p.locator("#cwd")).to_contain_text("最近解析")
    click("#cwd .dir-link")
    expect(p.locator("#cwd .dir-link")).to_have_attribute("data-note", "已复制")
    assert p.evaluate("navigator.clipboard.readText()") == str(home)
    before=p.evaluate("data.session.executions.map(x=>[x.Config.Cwd,x.ResolvedCwd])")
    assert sorted(before)==[[".",str(home)],["alias",str(home)]]
    p.select_option("#trace","reviewer")
    expect(p.locator("#cwd")).to_contain_text("@reviewer")
    p.select_option("#trace","")
    click("#usage")
    expect(p.locator("#fields")).to_contain_text("tokens")
    click("#dismiss")
    p.select_option("#trace", "reviewer")
    expect(p.locator("#messages .execution")).to_have_count(1)
    p.select_option("#trace", "")
    p.locator("#messages .execution.completed").first.get_by_role("button", name="详情").click()
    expect(p.locator("#fields .dir-link")).to_have_text(str(home))
    click("text=回放执行记录")
    expect(p.locator("#fields")).to_contain_text("记录完整")
    expect(p.locator("#fields pre").last).to_contain_text('"cwd": "' + str(home) + '"')
    click("#dismiss")
    with p.expect_download():
        click("#export")
    p.once("dialog", lambda dialog: dialog.accept("renamed"))
    click("#rename")
    expect(p.locator("#title")).to_have_text("renamed")
    click("text=＋ 子会话")
    expect(p.locator("#childPath")).to_have_attribute("placeholder", "@main · .")
    fill("#childTitle", "child-test")
    click("#save")
    expect(p.locator("#title")).to_have_text("child-test")
    click("text=↖ 父会话")
    expect(p.locator("#title")).to_have_text("renamed")
    click("text=子会话 0/1")
    click(".childRow")
    expect(p.locator("#title")).to_have_text("child-test")
    p.once("dialog", lambda dialog: dialog.accept())
    click("#delete")
    expect(p.locator("#error")).to_contain_text("请先关闭子会话")
    click(".sessionBadge")
    p.select_option("#sessionStatus", "closed")
    fill("#result", "child result")
    click("#save")
    expect(p.locator(".sessionBadge")).to_contain_text("已关闭")
    p.once("dialog", lambda dialog: dialog.accept())
    click("#delete")
    expect(p.locator("#title")).to_have_text("renamed")
    print("history and child ok")

    def tab(text):
        p.locator("#tabs").get_by_text(text, exact=True).click()

    for section, name, fields in [
        ("全局助手", "tester", {"profileModel": "demo", "profileEffort": "high"}),
        ("业务规则", "days", {"ruleValue": "7"}),
        ("知识索引", "demo", {"description": "example", "scope": "scope", "source": "source"}),
        ("技能", "testskill", {"skillBody": "test skill body"}),
        ("工作流", "testing", {"workflowBody": "# testing\n1. Read requirements"}),
        ("模型", "custom-model", {"targets": "dev/claude"}),
        ("MCP 服务", "docs", {"serviceDescription": "documentation"}),
    ]:
        click("#library")
        tab(section)
        fill("#resourceName", name)
        for key, value in fields.items():
            fill("#" + key, value)
        click("#save")
        expect(p.locator("#editor")).to_be_hidden()
        click("#library")
        tab(section)
        p.locator("#items").get_by_text(name, exact=True).click()
        for key, value in fields.items():
            expect(p.locator("#" + key)).to_have_value(value + "\n" if key == "workflowBody" else value)
        click("#dismiss")
        print(section, "ok")
    click("#library")
    tab("资源目录")
    fill("#searchResources", "testskill")
    click("text=技能 / testskill")
    expect(p.locator("#skillBody")).to_have_value("test skill body")
    p.once("dialog", lambda dialog: dialog.accept())
    click("#remove")
    expect(p.locator("#editor")).to_be_hidden()
    click("#library")
    tab("知识索引")
    click("text=按助手试查")
    fill("#query", "demo")
    p.get_by_role("button", name="检索", exact=True).click()
    expect(p.locator("#fields")).to_contain_text("example")
    click("text=返回索引")
    tab("机器")
    expect(p.locator(".machine-root .dir-link")).to_have_text(str(home))
    click(".models summary")
    expect(p.locator(".models")).to_contain_text("Native Demo")
    click("text=设置 dev")
    expect(p.locator("#cap0")).to_have_attribute("placeholder", "1")
    expect(p.locator("#idleTimeout")).to_have_attribute("placeholder", "10m")
    expect(p.locator("#idleTimeout")).to_have_value("")
    fill("#idleTimeout", "30m")
    expect(p.locator("#machineModel0Summary")).to_contain_text("Native Demo")
    fill("#machineName", "my machine")
    fill("#machineModel0", "demo")
    p.select_option("#machineEffort0", "low")
    click("#save")
    expect(p.locator("#provider")).to_contain_text("my machine")
    expect(p.locator("#host")).to_contain_text("空闲回收 30m")
    expect(p.locator("#modelSummary")).to_contain_text("high · 指定")
    fill("#model", "")
    expect(p.locator("#modelSummary")).to_contain_text("demo · 执行机")
    expect(p.locator("#modelSummary")).to_contain_text("low · 执行机")
    click("#apply")
    expect(p.locator("#feedback")).to_contain_text("已保存")
    p.reload()
    expect(p.locator("#model")).to_have_value("")
    expect(p.locator("#effort")).to_have_value("")
    expect(p.locator("#modelSummary")).to_contain_text("low · 执行机")
    click("#addAgent")
    p.select_option("#profile", "tester")
    expect(p.locator("#memberModelSummary")).to_contain_text("demo · 全局助手")
    expect(p.locator("#memberModelSummary")).to_contain_text("high · 全局助手")
    fill("#memberModel", "default")
    expect(p.locator("#memberModelSummary")).to_contain_text("Native Demo（default） · 指定")
    expect(p.locator("#memberModelSummary")).not_to_contain_text("high · 全局助手")
    click("#dismiss")
    p.select_option("#workflow", "testing")
    expect(p.locator("#workflow")).to_have_value("testing")
    click("#mention")
    click("#choices button:first-child")
    expect(p.locator("#text")).to_have_value("@main ")
    fill("#text", "@main file check")
    p.set_input_files(
        "#attachments", {"name": "demo.txt", "mimeType": "text/plain", "buffer": b"example"}
    )
    p.locator("#fileList").get_by_text("插入",exact=True).click()
    expect(p.locator("#text")).to_have_value("@main file check[[file:1]]")
    click("#send")
    expect(p.locator("#messages .body").get_by_text("demo reply")).to_have_count(3)
    expect(p.locator("#messages")).to_contain_text("〔附件 ")
    expect(p.locator("#messages .execution").last).to_contain_text("demo · low")
    p.locator("#messages .execution button").last.click()
    with p.expect_download():
        p.get_by_text("下载附件").click()
    click("#dismiss")
    click("text=协作设置")
    expect(p.locator("#autoLimit")).to_have_value("30")
    old_policy = p.evaluate("({id, policy:data.session.policy})")
    p.select_option("#coordinationPolicy","owner/v1")
    p.select_option("#interactionPolicy","text/v1")
    p.select_option("#contextSelection","same-sender/v1")
    fill("#autoLimit", "7")
    click("#save")
    expect(p.locator("#editor")).to_be_hidden()
    click("text=协作设置")
    conflict = p.evaluate("""async payload => {
        try { await request("policy", payload); return 200 }
        catch (error) { return error.status }
    }""", old_policy)
    assert conflict == 409, conflict
    expect(p.locator("#autoLimit")).to_have_value("7")
    expect(p.locator("#coordinationPolicy")).to_have_value("owner/v1")
    expect(p.locator("#interactionPolicy")).to_have_value("text/v1")
    expect(p.locator("#contextSelection")).to_have_value("same-sender/v1")
    click("#dismiss")
    click("text=定时消息")
    fill("#scheduledText", "future")
    fill("#idleSeconds", "3600")
    click("#save")
    expect(p.locator("#editor")).to_be_hidden()
    click("text=定时消息")
    click("text=停用计划")
    expect(p.locator("#editor")).to_be_hidden()
    main = p.locator(".member-card").filter(has_text="main").first
    main.get_by_text("下线", exact=True).click()
    expect(main).to_contain_text("已下线")
    fill("#text", "@main resume after offline")
    click("#send")
    expect(p.locator("#messages")).to_contain_text("成员离线")
    main.get_by_text("上线", exact=True).click()
    expect(main).to_contain_text("下线")
    p.get_by_text("重新投递", exact=True).click()
    expect(p.locator("#messages .body").get_by_text("demo reply")).to_have_count(4)
    print("Policy, trigger cancellation, offline skip and redelivery OK")
    fill("#text", "SLOW")
    click("#send")
    expect(p.locator("#messages .execution.running")).to_be_visible()
    p.select_option("#delivery", "new")
    fill("#text", "queued")
    click("#send")
    p.get_by_text("撤回消息").click()
    expect(p.locator("#messages")).not_to_contain_text("queued")
    click("#stop")
    expect(p.locator("#stop")).to_be_hidden(timeout=12000)
    click(".sessionBadge")
    p.select_option("#sessionStatus", "closed")
    click("text=使用最近一次回复")
    expect(p.locator("#result")).to_have_value("demo reply")
    click("#save")
    expect(p.locator(".sessionBadge")).to_contain_text("已关闭")
    click(".sessionBadge")
    p.once("dialog", lambda d: d.accept())
    click("text=确认验收")
    click("text=沉淀经验与方法")
    fill("#reviewName", "reviewed")
    click("text=填入负责人最近的回复")
    click("#save")
    expect(p.locator("#editor")).to_be_hidden()
    click("#library")
    tab("技能")
    click("text=reviewed")
    expect(p.locator("#skillBody")).to_have_value("demo reply")
    click("#dismiss")
    fill("#filter", "no such tag")
    expect(p.locator("#sessions button")).to_have_count(0)
    fill("#filter", "sample")
    expect(p.locator("#sessions button")).to_have_count(1)
    p.select_option("#sessionFilter", "active")
    expect(p.locator("#sessions button")).to_have_count(0)
    p.select_option("#sessionFilter", "closed")
    expect(p.locator("#sessions button")).to_have_count(1)
    print("Machine settings, attachments, withdrawal, stop, review and filters OK")


if __name__ == "__main__":
    run(Path(sys.argv[1]).resolve())
