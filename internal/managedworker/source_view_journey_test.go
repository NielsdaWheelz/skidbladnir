package managedworker

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/NielsdaWheelz/skidbladnir/internal/api"
)

func TestViewDiagnosesOldWorkerAndVerifiesNativeThread(t *testing.T) {
	for _, test := range []struct {
		name  string
		reply func(string) string
		err   error
	}{
		{"listening old worker", func(op string) string {
			if op == "status" {
				return `{"state":"idle"}`
			}
			return ""
		}, ErrPassageProtocol},
		{"crashed worker", func(string) string { return "" }, io.EOF},
		{"wrong native thread", func(string) string {
			return `{"state":"page","blocks":[],"thread":"wrong","epoch":"epoch"}`
		}, ErrReviewThreadChanged},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory, err := os.MkdirTemp("/tmp", "skid-view-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := os.RemoveAll(directory); err != nil {
					t.Error(err)
				}
			})
			path := filepath.Join(directory, "worker.sock")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			go func() {
				for {
					conn, err := listener.Accept()
					if err != nil {
						return
					}
					var req Request
					if err := json.NewDecoder(conn).Decode(&req); err == nil {
						if body := test.reply(req.Op); body != "" {
							_, _ = io.WriteString(conn, body)
						}
					}
					_ = conn.Close()
				}
			}()
			_, err = ReadView(t.Context(), path, "account", api.ReviewPageRequest{Latest: true, Conversation: &api.ReviewConversation{Thread: "expected"}})
			if !errors.Is(err, test.err) {
				t.Fatalf("got %v, want %v", err, test.err)
			}
		})
	}
}
