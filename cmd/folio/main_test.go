package main

import (
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// S56: `folio` with no arguments, and `folio serve`, start the server.
func TestS56_NoArgumentsStartsTheServer(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "folio")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, args := range [][]string{nil, {"serve"}} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "FOLIO_DATA_DIR="+t.TempDir(), "FOLIO_PRIVATE_ADDR="+addr)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		ok := false
		for i := 0; i < 100 && !ok; i++ {
			if res, err := http.Get("http://" + addr + "/healthz"); err == nil {
				res.Body.Close()
				ok = res.StatusCode == 200
			}
			time.Sleep(50 * time.Millisecond)
		}
		cmd.Process.Kill()
		cmd.Wait()
		if !ok {
			t.Errorf("args %v: server did not start", args)
		}
	}
}
