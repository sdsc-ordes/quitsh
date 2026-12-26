//go:build test && (test_small || test_all)

package dag

import (
	"testing"

	"github.com/sdsc-ordes/quitsh/pkg/component"
	"github.com/sdsc-ordes/quitsh/pkg/component/stage"
	"github.com/sdsc-ordes/quitsh/pkg/component/step"
	"github.com/sdsc-ordes/quitsh/pkg/component/target"
	"github.com/sdsc-ordes/quitsh/pkg/runner"
	"github.com/sdsc-ordes/quitsh/pkg/runner/factory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testRunner records that it was run.
type testRunner struct {
	ran bool
}

func (r *testRunner) ID() runner.RegisterID {
	return "test-runner"
}

func (r *testRunner) Run(_ runner.IContext) error {
	r.ran = true

	return nil
}

func TestExecuteUnknownRunnerSerial(t *testing.T) {
	testExecuteUnknownRunner(t, false)
}

func TestExecuteUnknownRunnerParallel(t *testing.T) {
	testExecuteUnknownRunner(t, true)
}

// testExecuteUnknownRunner checks that an unknown runner gives an error
// and that no other target runs.
func testExecuteUnknownRunner(t *testing.T, parallel bool) {
	t.Helper()

	// Create a simple graph:
	// known <- unknown
	conf := &component.Config{
		Name:     "1",
		Language: "go",
		Targets: map[string]*target.Config{
			"known": {
				Stage: "build",
				Steps: []step.Config{{RunnerID: "test-runner"}},
			},
			"unknown": {
				Stage:        "build",
				Steps:        []step.Config{{RunnerID: "does-not-exist"}},
				Dependencies: []target.ID{"self::known"},
			},
		},
	}
	err := conf.Init()
	require.NoError(t, err)
	comp := component.NewComponent(conf, "/repo/components/1", "", "")

	nodes, prios, err := DefineExecutionOrder([]*component.Component{&comp}, rootDir)
	require.NoError(t, err)
	require.Len(t, nodes, 2)

	run := &testRunner{}
	fac := factory.NewFactory(stage.NewDefaults())
	err = fac.Register("test-runner", runner.RunnerData{
		Creator: func(_ step.AuxConfig) (runner.IRunner, error) {
			return run, nil
		},
		// The toolchain `nix` is always available.
		DefaultToolchain: "nix",
	})
	require.NoError(t, err)

	err = Execute(nodes, prios, fac, nil, nil, "/", parallel)
	assert.ErrorContains(t, err, "does-not-exist")
	assert.False(t, run.ran, "No target must run if a runner cannot be created.")
}
