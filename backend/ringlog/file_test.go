package ringlog

import (
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAttachFileWritesEntries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "backend.log")
	if err := AttachFile(path); err != nil {
		t.Fatalf("AttachFile: %v", err)
	}
	defer AttachFile("")
	CaptureStdLog()
	Clear()
	Push(LevelWarn, "kernel", "dial failed")
	log.Printf("plain standard line")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	text := string(data)
	if !strings.Contains(text, " warn kernel dial failed\n") {
		t.Fatalf("missing structured entry: %q", text)
	}
	if !strings.Contains(text, " info server plain standard line\n") {
		t.Fatalf("missing standard log entry: %q", text)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("log file mode = %o, want 600", info.Mode().Perm())
	}
}

func TestAttachFileEmptyDisables(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backend.log")
	if err := AttachFile(path); err != nil {
		t.Fatalf("AttachFile: %v", err)
	}
	if err := AttachFile(""); err != nil {
		t.Fatalf("disable: %v", err)
	}
	Clear()
	Push(LevelInfo, "server", "after disable")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(data), "after disable") {
		t.Fatalf("disabled file still received entries: %q", data)
	}
}
