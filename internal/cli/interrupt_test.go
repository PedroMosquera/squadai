package cli

import (
	"bytes"
	"errors"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/PedroMosquera/squadai/internal/exitcode"
)

func TestApply_Interrupted_GoesBackAndFails(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		for _, flags := range [][]string{{"--no-review"}, {"--no-review", "--json"}} {
			t.Run(sig.String()+strings.Join(flags, ""), func(t *testing.T) {
				// Without this a signal that apply does not handle ends the test program.
				caught := make(chan os.Signal, 100)
				signal.Notify(caught, sig)
				defer signal.Stop(caught)

				for range 20 {
					newMachineWithEveryTool(t)
					project := t.TempDir()
					t.Chdir(project)
					writeUserFile(t, filepath.Join(project, "AGENTS.md"), "# Mine\n")
					var out bytes.Buffer
					if err := RunInit([]string{"--methodology=tdd", everyTool, "--json"}, &out); err != nil {
						t.Fatal(err)
					}
					before := projectFiles(t, project)

					first := filepath.Join(project, "AGENTS.md")
					stop, stopped := make(chan struct{}), make(chan struct{})
					go func() {
						defer close(stopped)
						for {
							select {
							case <-stop:
								return
							default:
							}
							if data, err := os.ReadFile(first); err == nil && len(data) > len("# Mine\n") {
								_ = syscall.Kill(os.Getpid(), sig)
								return
							}
						}
					}()
					out.Reset()
					err := RunApply(flags, &out)
					close(stop)
					<-stopped
					if err == nil {
						continue // it was done before the signal came
					}
					var shown *exitcode.AppError
					if !errors.As(err, &shown) || shown.Code == 0 || !strings.Contains(shown.Msg, "interrupted") {
						t.Fatalf("error = %v, want one that says the apply was interrupted\n%.500s", err, out.String())
					}
					if after := projectFiles(t, project); !maps.Equal(after, before) {
						t.Error("the files are not as they were")
						sameFiles(t, after, before)
					}
					if _, err := os.Stat(filepath.Join(project, ".squadai", "managed.json")); !os.IsNotExist(err) {
						t.Errorf("the record of the undone apply is still there (%v)", err)
					}
					applyProject(t)
					passesEveryVerify(t)
					return
				}
				t.Fatal("20 applies in a row ran to the end")
			})
		}
	}
}
