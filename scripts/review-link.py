"""Issue a one-time login link locally, outside the public HTTP API."""

import hashlib
import secrets
import sys
from pathlib import Path
from urllib.parse import urlsplit


def issue(home, origin):
    url = urlsplit(origin)
    if url.scheme not in ("http", "https") or not url.hostname or url.username or origin != f"{url.scheme}://{url.netloc}":
        raise SystemExit("Expected an HTTP(S) origin without a path")
    directory = home / "review"
    directory.mkdir(mode=0o700, exist_ok=True)
    if directory.is_symlink() or directory.stat().st_mode & 0o077:
        raise SystemExit("Expected a private review directory (chmod 700)")
    token = secrets.token_hex(32)
    digest = hashlib.sha256(token.encode()).hexdigest()
    (directory / (digest + ".invite")).touch(mode=0o600, exist_ok=False)
    return origin + "/login.html#review=" + token


if __name__ == "__main__":
    if len(sys.argv) != 3:
        raise SystemExit("usage: python3 review-link.py SERVER_HOME ORIGIN")
    print(issue(Path(sys.argv[1]), sys.argv[2].rstrip("/")))
