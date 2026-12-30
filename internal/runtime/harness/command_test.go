package harness

import (
	"os"
	"runtime"
	"testing"
)

func TestLiteralArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX printf")
	}
	dir := t.TempDir() + "/repo ' quoted"
	spec := Spec{Command: "printf"}
	msg := "don't expand $(false) $HOME\nsecond line"
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	out, err := Command(spec, OpenOptions{Cwd: dir}, []string{"%s", msg}).CombinedOutput()
	if err != nil || string(out) != msg {
		t.Fatalf("%v %q", err, out)
	}
}
