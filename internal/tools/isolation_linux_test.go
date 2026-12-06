package tools

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/jiangbo202/pigo/internal/model"
)

func TestBubblewrapWorkspaceAndNetworkIsolation(t *testing.T) {
	if os.Getenv("PIGO_TEST_BWRAP") != "1" {
		t.Skip("set PIGO_TEST_BWRAP=1 on a Linux host with working Bubblewrap user namespaces")
	}
	parent := t.TempDir()
	workspace := filepath.Join(parent, "项目 路径")
	outside := filepath.Join(parent, "outside.txt")
	if err := os.Mkdir(workspace, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	isolation, err := NewShellIsolation(workspace)
	if err != nil {
		t.Fatal(err)
	}
	command := fmt.Sprintf(`test ! -e %q && ! ( : >/dev/tcp/127.0.0.1/%d ) && printf ok > inside.txt`, outside, listener.Addr().(*net.TCPAddr).Port)
	result := isolation.RunDirect(t.Context(), workspace, command, io.Discard)
	if result.Status != model.ToolOK {
		t.Fatalf("sandbox did not enforce the fixture policy: %+v", result)
	}
	data, err := os.ReadFile(filepath.Join(workspace, "inside.txt"))
	if err != nil || string(data) != "ok" {
		t.Fatalf("workspace was not writable: %q (%v)", data, err)
	}
}
