//go:build test && (test_small || test_all)

package dag

import (
	"sync"
	"testing"

	"github.com/sdsc-ordes/quitsh/pkg/component"
	"github.com/sdsc-ordes/quitsh/pkg/component/stage"
	"github.com/sdsc-ordes/quitsh/pkg/component/step"
	"github.com/sdsc-ordes/quitsh/pkg/component/target"
	"github.com/sdsc-ordes/quitsh/pkg/errors"
	"github.com/sdsc-ordes/quitsh/pkg/runner"
	"github.com/sdsc-ordes/quitsh/pkg/runner/factory"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	cancelRunnerOk    = "ok"
	cancelRunnerFail  = "fail"
	cancelRunnerMulti = "multi"
)

// runRecorder counts the successful and failed runs per target.
type runRecorder struct {
	mu   sync.Mutex
	runs map[target.ID]int
}

// recordRunner records its run and fails if `fail` is set.
type recordRunner struct {
	id   runner.RegisterID
	fail bool
	rec  *runRecorder
}

func (r *recordRunner) ID() runner.RegisterID {
	return r.id
}

func (r *recordRunner) Run(ctx runner.IContext) error {
	r.rec.mu.Lock()
	defer r.rec.mu.Unlock()
	r.rec.runs[ctx.Target()]++

	if r.fail {
		return errors.New("runner failed on purpose")
	}

	return nil
}

func TestExecuteDependentsMultiStepSerial(t *testing.T) {
	testExecuteDependentsMultiStep(t, false)
}

func TestExecuteDependentsMultiStepParallel(t *testing.T) {
	testExecuteDependentsMultiStep(t, true)
}

func TestExecuteDependentsMultiRunnerSerial(t *testing.T) {
	testExecuteDependentsMultiRunner(t, false)
}

func TestExecuteDependentsMultiRunnerParallel(t *testing.T) {
	testExecuteDependentsMultiRunner(t, true)
}

func TestExecuteDependentsFailedSerial(t *testing.T) {
	testExecuteDependentsFailed(t, false)
}

func TestExecuteDependentsFailedParallel(t *testing.T) {
	testExecuteDependentsFailed(t, true)
}

// testExecuteDependentsMultiStep checks that dependents run
// after a target with two successful steps.
func testExecuteDependentsMultiStep(t *testing.T, parallel bool) {
	t.Helper()

	runs, err := executeChain(t, parallel, cancelRunnerOk, cancelRunnerOk)
	require.NoError(t, err)
	assert.Equal(t, map[target.ID]int{"1::a": 2, "1::b": 1, "1::c": 1}, runs)
}

// testExecuteDependentsMultiRunner checks that dependents run
// after a target with one step which has two successful runners.
func testExecuteDependentsMultiRunner(t *testing.T, parallel bool) {
	t.Helper()

	runs, err := executeChain(t, parallel, cancelRunnerMulti)
	require.NoError(t, err)
	assert.Equal(t, map[target.ID]int{"1::a": 2, "1::b": 1, "1::c": 1}, runs)
}

// testExecuteDependentsFailed checks that direct and indirect dependents
// are skipped if any step of a target fails.
func testExecuteDependentsFailed(t *testing.T, parallel bool) {
	t.Helper()

	tests := []struct {
		name  string
		steps []runner.RegisterID
		runsA int
	}{
		{"only step", []runner.RegisterID{cancelRunnerFail}, 1},
		{"first step", []runner.RegisterID{cancelRunnerFail, cancelRunnerOk}, 1},
		{"last step", []runner.RegisterID{cancelRunnerOk, cancelRunnerFail}, 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			runs, err := executeChain(t, parallel, tt.steps...)
			require.ErrorContains(t, err, "runner failed on purpose")
			assert.Equal(t, map[target.ID]int{"1::a": tt.runsA}, runs,
				"Dependents of a failed target must not run.")
		})
	}
}

// executeChain executes the graph `a <- b <- c`, where `a` has one step for each
// runner in `stepsA`. It returns how many runners have run for each target.
func executeChain(
	t *testing.T,
	parallel bool,
	stepsA ...runner.RegisterID,
) (map[target.ID]int, error) {
	t.Helper()

	steps := make([]step.Config, 0, len(stepsA))
	for _, id := range stepsA {
		steps = append(steps, step.Config{RunnerID: id})
	}

	conf := &component.Config{
		Name:     "1",
		Language: "go",
		Targets: map[string]*target.Config{
			"a": {Stage: "build", Steps: steps},
			"b": {
				Stage:        "build",
				Steps:        []step.Config{{RunnerID: cancelRunnerOk}},
				Dependencies: []target.ID{"self::a"},
			},
			"c": {
				Stage:        "build",
				Steps:        []step.Config{{RunnerID: cancelRunnerOk}},
				Dependencies: []target.ID{"self::b"},
			},
		},
	}
	require.NoError(t, conf.Init())
	comp := component.NewComponent(conf, "/repo/components/1", "", "")

	nodes, prios, err := DefineExecutionOrder([]*component.Component{&comp}, rootDir)
	require.NoError(t, err)
	require.Len(t, nodes, 3)

	rec := &runRecorder{runs: map[target.ID]int{}}
	data := func(id runner.RegisterID, fail bool) runner.RunnerData {
		return runner.RunnerData{
			Creator: func(_ step.AuxConfig) (runner.IRunner, error) {
				return &recordRunner{id: id, fail: fail, rec: rec}, nil
			},
			// The toolchain `nix` is always available.
			DefaultToolchain: "nix",
		}
	}

	fac := factory.NewFactory(stage.NewDefaults())
	require.NoError(t, fac.Register(cancelRunnerOk, data(cancelRunnerOk, false)))
	require.NoError(t, fac.Register(cancelRunnerFail, data(cancelRunnerFail, true)))
	require.NoError(t, fac.Register(cancelRunnerMulti,
		data(cancelRunnerMulti, false), data(cancelRunnerMulti, false)))

	err = Execute(nodes, prios, fac, nil, nil, "/", parallel)

	return rec.runs, err
}
