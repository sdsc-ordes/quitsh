//go:build test && (test_small || test_all)

package processcompose

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sdsc-ordes/quitsh/pkg/exec"
	fs "github.com/sdsc-ordes/quitsh/pkg/filesystem"
	"github.com/sdsc-ordes/quitsh/pkg/log"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	dbRunning    = `{"state":{"name":"db","status":"Running","is_ready":"Not Ready"}}`
	dbReady      = `{"state":{"name":"db","status":"Running","is_ready":"Ready"}}`
	dbCompleted  = `{"state":{"name":"db","status":"Completed","is_ready":"Not Ready"}}`
	webRunning   = `{"state":{"name":"web","status":"Running","is_ready":"Not Ready"}}`
	webReady     = `{"state":{"name":"web","status":"Running","is_ready":"Ready"}}`
	otherRunning = `{"state":{"name":"other","status":"Running","is_ready":"Ready"}}`
)

func TestWaitTill(t *testing.T) {
	dbAndWeb := []ProcessCond{
		{Name: "db", State: ProcessReady},
		{Name: "web", State: ProcessReady},
	}
	dbTwiceAndWeb := []ProcessCond{
		{Name: "db", State: ProcessRunning},
		{Name: "db", State: ProcessReady},
		{Name: "web", State: ProcessReady},
	}

	tests := []struct {
		name      string
		conds     []ProcessCond
		events    []string
		fulfilled bool
	}{
		{"all ready", dbAndWeb, []string{dbRunning, webRunning, dbReady, webReady}, true},
		{"one missing", dbAndWeb, []string{dbReady, webRunning, otherRunning}, false},
		{"same process reports twice", dbAndWeb, []string{dbReady, dbReady}, false},
		{"repeated, then all ready", dbAndWeb, []string{dbReady, dbReady, webReady}, true},
		{
			"two conditions on one process, other missing",
			dbTwiceAndWeb,
			[]string{dbRunning, dbReady, webRunning},
			false,
		},
		{
			"two conditions on one process, all ready",
			dbTwiceAndWeb,
			[]string{dbReady, dbReady, webReady},
			true,
		},
		{
			"completed after fulfilled aborts",
			dbAndWeb,
			[]string{dbReady, dbCompleted, webReady},
			false,
		},
		{
			"short process stays fulfilled",
			[]ProcessCond{
				{Name: "db", State: ProcessRunning, NoFailOnCompleted: true},
				{Name: "web", State: ProcessReady},
			},
			[]string{dbRunning, dbCompleted, webReady},
			true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fulfilled, err := newFakeCtx(t, tt.events).
				WaitTill(t.Context(), log.NewLogger("test"), tt.conds...)
			require.NoError(t, err)
			assert.Equal(t, tt.fulfilled, fulfilled)
		})
	}
}

// newFakeCtx returns a context with a fake `process-compose`
// which prints all `events` and then exits.
func newFakeCtx(t *testing.T, events []string) *ProcessComposeCtx {
	t.Helper()
	dir := t.TempDir()

	file := filepath.Join(dir, "events")
	data := strings.Join(events, "\n") + "\n"
	require.NoError(t, os.WriteFile(file, []byte(data), fs.DefaultPermissionsFile))

	// Only the existence of the socket is checked.
	socket := filepath.Join(dir, "pc.sock")
	require.NoError(t, os.WriteFile(socket, nil, fs.DefaultPermissionsFile))

	cmd := exec.NewCmdCtxBuilder().
		BaseCmd("sh").
		BaseArgs("-c", `cat "$0"`, file).
		Build()

	return &ProcessComposeCtx{CmdContext: *cmd, socket: socket}
}
