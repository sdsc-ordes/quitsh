package dag

import (
	"fmt"

	taskflow "github.com/noneback/go-taskflow"
	"github.com/sdsc-ordes/quitsh/pkg/component/step"
	"github.com/sdsc-ordes/quitsh/pkg/component/target"
	"github.com/sdsc-ordes/quitsh/pkg/config"
	"github.com/sdsc-ordes/quitsh/pkg/errors"
	"github.com/sdsc-ordes/quitsh/pkg/log"
	"github.com/sdsc-ordes/quitsh/pkg/runner"
	"github.com/sdsc-ordes/quitsh/pkg/runner/factory"
	"github.com/sdsc-ordes/quitsh/pkg/toolchain"
)

const MaxCoroutineConcurrency = 10000

// executeConcurrent executes the DAG concurrent.
func executeConcurrent(
	targetNodes TargetNodeMap,
	runnerFactory factory.IFactory,
	toolchainDispatcher toolchain.IDispatcher,
	config config.IConfig,
	rootDir string,
	opts ...ExecuteOption,
) error {
	opt := execOption{}
	if e := opt.Apply(opts...); e != nil {
		return e
	}

	executor := taskflow.NewExecutor(MaxCoroutineConcurrency)
	tf := taskflow.NewTaskFlow("DAG")

	var buildError error

	tasks := make(map[target.ID]*taskflow.Task, 0)
	for _, node := range targetNodes {
		// Create all runners before the flow starts, to not run any target on errors.
		stepRunners := make([][]factory.RunnerInstance, len(node.Target.Steps))
		for stepIdx := range node.Target.Steps {
			runners, e := createRunners(
				runnerFactory, node, &node.Target.Steps[stepIdx], stepIdx, &opt)

			stepRunners[stepIdx] = runners
			buildError = errors.Combine(buildError, e)
		}

		tgtTask := tf.NewSubflow(node.Target.ID.String(),
			func(sf *taskflow.Subflow) {
				stepTasks := []*taskflow.Task{}

				for stepIdx := range node.Target.Steps {
					stepTask := sf.NewSubflow(
						fmt.Sprintf("%v::step-%v", node.Target.ID, stepIdx),

						func(sf *taskflow.Subflow) {
							addRunnerTasks(
								config,
								toolchainDispatcher,
								stepRunners[stepIdx],
								rootDir,
								sf, node,
								&node.Target.Steps[stepIdx],
								stepIdx)
						},
					)
					stepTasks = append(stepTasks, stepTask)
				}

				// Link all steps together.
				for i := 1; i < len(stepTasks); i++ {
					stepTasks[i].Succeed(stepTasks[i-1])
				}
			})

		tasks[node.Target.ID] = tgtTask
	}

	// Link together all target tasks.
	for id, task := range tasks {
		t := targetNodes[id]

		for _, b := range t.Backward {
			t, ok := tasks[b.Target.ID]
			if !ok {
				log.Panic(
					"Could not find task for target '%v'. " +
						"Something is wrong with the DAG!")
			}

			task.Succeed(t)
		}
	}

	if buildError != nil {
		return errors.AddContext(buildError,
			"Build errors while constructing the task flowk.")
	}

	executor.Run(tf).Wait()

	var summary Summary
	for _, n := range targetNodes {
		summary.AddStatus(n.Execution.Runners...)
	}
	summary.Log()

	return summary.allErrors
}

// createRunners creates all runners for the step `step`.
// It returns no runners if the step is excluded by the tags.
func createRunners(
	runnerFactory factory.IFactory,
	node *TargetNode,
	step *step.Config,
	stepIdx int,
	opt *execOption,
) (runners []factory.RunnerInstance, err error) {
	if !step.Include.TagExpr.Matches(opt.Tags) {
		log.Debugf(
			"Target: '%v' -> step idx: '%v' excluded: expr '%v' "+
				"does not match for tags '%q'",
			node.Target.ID, stepIdx,
			step.Include.TagExpr.String(), opt.Tags)

		return nil, nil
	}

	if step.RunnerID != "" {
		runners, err = runnerFactory.CreateByID(
			step.RunnerID, step.Toolchain, step.ConfigRaw)
	} else if step.Runner != "" {
		runners, err = runnerFactory.CreateByKey(
			runner.NewRegisterKey(node.Target.Stage, step.Runner),
			step.Toolchain,
			step.ConfigRaw,
		)
	}

	if err != nil {
		return nil, errors.AddContext(err,
			"could not instantiate runner for target '%v'", node.Target.ID)
	}

	return runners, nil
}

// addRunnerTasks adds a task for each runner in `runners` to the subflow `sf`.
func addRunnerTasks(
	config config.IConfig,
	toolchainDispatcher toolchain.IDispatcher,
	runners []factory.RunnerInstance,
	rootDir string,
	sf *taskflow.Subflow,
	node *TargetNode,
	step *step.Config,
	stepIdx int,
) {
	newTask := func(
		name string,
		logger log.ILog,
		runner factory.RunnerInstance,
		status *RunnerStatus,
		runnerIdx int) func() {
		return func() {
			*status = RunnerStatus{
				ExecStatusNotRun,
				nil,
				node.Comp.Name(),
				node.Target.ID,
				step.Index,
				runner.RunnerID,
			}

			// Always on finish propagate exec status.
			defer func() { node.PropagateExecStatus() }()

			if node.Execution.Cancel {
				log.Debugf(
					"Runner '%v' for target '%v' is cancelled by dependency.",
					runnerIdx,
					node.Target.ID,
				)

				return
			} else if node.StatusAnyFailed() {
				log.Debugf(
					"Target '%v' is failed already. Skip runner '%v', step: '%v'.",
					node.Target.ID,
					runner.RunnerID,
					stepIdx,
				)

				return
			}

			var err error
			defer func() {
				if r := recover(); r != nil {
					err = errors.Combine(
						err, errors.New("panic in runner task '%v': %v",
							name, r))
				}

				if err != nil {
					err = errors.AddContext(err,
						"Runner '%v' for target '%v' failed.",
						runnerIdx,
						node.Target.ID)
					status.Error = err
					status.Status = ExecStatusFailed
				} else {
					status.Status = ExecStatusSuccess
				}
			}()

			err = ExecuteRunner(
				logger,
				node.Comp,
				node.Target.ID,
				step.Index,
				runnerIdx,
				runner.Runner,
				runner.Toolchain,
				toolchainDispatcher,
				config,
				rootDir,
			)
		}
	}

	runnerTasks := []*taskflow.Task{}
	for runnerIdx, runner := range runners {
		n := fmt.Sprintf("%v::step-%v::%v", node.Target.ID, step.Index, runnerIdx)

		logger := log.NewLogger(node.Target.ID.String())
		status := node.Execution.AddRunnerStatus()

		runnerTask := sf.NewTask(n, newTask(n, logger, runner, status, runnerIdx))

		runnerTasks = append(runnerTasks, runnerTask)
	}

	// Link all runners on this step together.
	for i := 1; i < len(runnerTasks); i++ {
		runnerTasks[i].Succeed(runnerTasks[i-1])
	}
}
