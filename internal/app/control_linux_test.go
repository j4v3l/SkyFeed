package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/discord"
)

func TestPrivateControlSocket(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("only non-root accounts can be control peers")
	}
	peer, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "skyfeed-sock-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "control.sock")
	if err = os.WriteFile(path, []byte("occupied"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = openControlSocket(path, peer.Username); err == nil {
		t.Fatal("replaced regular file")
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err = openControlSocket(path, "root"); err == nil {
		t.Fatal("allowed root peer")
	}
	if err = os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = openControlSocket(path, peer.Username); err == nil {
		t.Fatal("allowed public parent")
	}
	if err = os.Chmod(dir, 0750); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 1)
	go func() {
		stopped <- serveControl(ctx, config.Administration{Socket: path, PeerUser: peer.Username}, func(_ context.Context, q discord.ControlRequest) discord.ControlResponse {
			if q.Op != "capabilities" {
				t.Error("unexpected call", q.Op)
			}
			return discord.ControlResponse{Version: 1, Ready: true, Status: "ok"}
		})
	}()
	for i := 0; i < 200; i++ {
		if st, err := os.Lstat(path); err == nil && st.Mode().Perm() == 0660 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if st, err := os.Lstat(path); err != nil || st.Mode().Perm() != 0660 || st.Mode()&os.ModeSocket == 0 {
		t.Fatalf("socket permissions: %v %v", st, err)
	}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}
	conn, err := dial(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if controlPeer(conn.(*net.UnixConn), uint32(os.Geteuid()+1)) {
		t.Fatal("incorrect peer accepted")
	}
	conn.Close()
	client := &http.Client{Transport: &http.Transport{DialContext: dial}, Timeout: time.Second * 2}
	const good = `{"op":"capabilities"}`
	for _, test := range []struct {
		path, body string
		code       int
	}{
		{"/v1/control", good, 200}, {"/api/v1/status", good, 400}, {"/v1/control?foo", good, 400},
		{"/v1/control", `{"op":"capabilities","extra":true}`, 400}, {"/v1/control", strings.Repeat("x", 8193), 413},
	} {
		response, err := client.Post("http://local"+test.path, "application/json", bytes.NewBufferString(test.body))
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != test.code || response.Header.Get("Cache-Control") != "no-store" {
			t.Error(test.path, response.StatusCode)
		}
		if test.code == 200 {
			var res discord.ControlResponse
			if err := json.NewDecoder(response.Body).Decode(&res); err != nil || !res.Ready {
				t.Error(fmt.Sprint(err), res)
			}
		}
		response.Body.Close()
	}
	cancel()
	if err = <-stopped; err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("socket left behind")
	}
}
