package runner

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

type jobInfo interface {
	matrix() map[string]interface{}
	steps() []*model.Step
	startContainer() common.Executor
	stopContainer() common.Executor
	closeContainer() common.Executor
	interpolateOutputs() common.Executor
	result(result string)
}

func newJobExecutor(info jobInfo, sf stepFactory, rc *RunContext) common.Executor {
	steps := make([]common.Executor, 0)
	preSteps := make([]common.Executor, 0)
	var postExecutor common.Executor

	steps = append(steps, func(ctx context.Context) error {
		logger := common.Logger(ctx)
		if len(info.matrix()) > 0 {
			logger.Infof("\U0001F9EA  Matrix: %v", info.matrix())
		}
		return nil
	})

	infoSteps := info.steps()

	if len(infoSteps) == 0 {
		return common.NewDebugExecutor("No steps found")
	}

	preSteps = append(preSteps, func(ctx context.Context) error {
		// Have to be skipped for some Tests
		if rc.Run == nil {
			return nil
		}
		rc.ExprEval = rc.NewExpressionEvaluator(ctx)
		// evaluate environment variables since they can contain
		// GitHub's special environment variables.
		for k, v := range rc.GetEnv() {
			rc.Env[k] = rc.ExprEval.Interpolate(ctx, v)
		}
		return nil
	})

	var setJobError = func(ctx context.Context, err error) error {
		if err == nil {
			return nil
		}
		logger := common.Logger(ctx)
		logger.Errorf("%v", err)
		common.SetJobError(ctx, err)
		return err
	}

	for i, stepModel := range infoSteps {
		if stepModel == nil {
			return func(_ context.Context) error {
				return fmt.Errorf("invalid Step %v: missing run or uses key", i)
			}
		}
		if stepModel.ID == "" {
			stepModel.ID = fmt.Sprintf("%d", i)
		}

		step, err := sf.newStep(stepModel, rc)

		if err != nil {
			return common.NewErrorExecutor(err)
		}

		preSteps = append(preSteps, useStepLogger(rc, stepModel, stepStagePre, step.pre().ThenError(setJobError)))

		stepExec := step.main()
		steps = append(steps, useStepLogger(rc, stepModel, stepStageMain, func(ctx context.Context) error {
			err := stepExec(ctx)
			if err != nil {
				_ = setJobError(ctx, err)
			} else if ctx.Err() != nil {
				_ = setJobError(ctx, ctx.Err())
			}
			return nil
		}))

		postExec := useStepLogger(rc, stepModel, stepStagePost, step.post().ThenError(setJobError))
		if postExecutor != nil {
			// run the post executor in reverse order
			postExecutor = postExec.Finally(postExecutor)
		} else {
			postExecutor = postExec
		}
	}

	stopContainerExecutor := newStopContainerExecutor(info, rc)

	var setJobResultExecutor common.Executor = func(ctx context.Context) error {
		jobError := common.JobError(ctx)
		setJobResult(ctx, info, rc, jobError == nil)
		return nil
	}

	pipeline := make([]common.Executor, 0)
	pipeline = append(pipeline, preSteps...)
	pipeline = append(pipeline, steps...)

	setup := common.NewFieldExecutor("step", "Set up job", common.NewFieldExecutor("stepid", []string{"--setup-job"},
		common.NewPipelineExecutor(common.NewInfoExecutor("\u2B50 Run Set up job"), info.startContainer(), rc.InitializeNodeTool()).
			Then(common.NewFieldExecutor("stepResult", model.StepStatusSuccess, common.NewInfoExecutor("  \u2705  Success - Set up job"))).
			ThenError(setJobError).OnError(common.NewFieldExecutor("stepResult", model.StepStatusFailure, common.NewInfoExecutor("  \u274C  Failure - Set up job")))))
	stepsAndPost := common.NewPipelineExecutor(pipeline...).
		Finally(func(ctx context.Context) error {
			var cancel context.CancelFunc
			if ctx.Err() != nil {
				// in case of an aborted run, we still should execute the
				// post steps to allow cleanup.
				ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
				defer cancel()
			}
			return postExecutor(ctx)
		})
	complete := common.NewFieldExecutor("step", "Complete job", common.NewFieldExecutor("stepid", []string{"--complete-job"},
		common.NewInfoExecutor("\u2B50 Run Complete job").
			Finally(stopContainerExecutor).
			Finally(
				info.interpolateOutputs().Finally(info.closeContainer()).Then(common.NewFieldExecutor("stepResult", model.StepStatusSuccess, common.NewInfoExecutor("  \u2705  Success - Complete job"))).
					OnError(common.NewFieldExecutor("stepResult", model.StepStatusFailure, common.NewInfoExecutor("  \u274C  Failure - Complete job"))),
			)))
	var jobPipeline common.Executor = func(ctx context.Context) error {
		err := setup(ctx)
		finish := complete
		if err == nil {
			err = stepsAndPost(ctx)
		} else {
			finish = stopContainerExecutor.Finally(info.closeContainer())
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		if err != nil && common.JobError(ctx) == nil {
			common.SetJobError(ctx, err)
		}
		cleanupErr := finish(cleanupCtx)
		if cleanupErr != nil {
			common.SetJobError(ctx, cleanupErr)
		}
		if err != nil {
			return err
		}
		return cleanupErr
	}
	jobPipeline = jobPipeline.Finally(setJobResultExecutor)

	return func(ctx context.Context) error {
		ctx, cancel := evaluateJobTimeout(ctx, rc)
		defer cancel()

		err := jobPipeline(ctx)
		printStepSummaries(ctx, rc)
		return err
	}
}

func newStopContainerExecutor(info jobInfo, rc *RunContext) common.Executor {
	return func(ctx context.Context) error {
		jobError := common.JobError(ctx)
		var err error
		if rc.Config.AutoRemove || jobError == nil {
			// always allow 1 min for stopping and removing the runner, even if we were cancelled
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
			defer cancel()

			logger := common.Logger(ctx)
			logger.Infof("Cleaning up container for job %s", rc.JobName)
			if err = info.stopContainer()(ctx); err != nil {
				logger.Errorf("Error while stop job container: %v", err)
			}
		}
		return err
	}
}

// acquireJobConcurrency waits for the job's concurrency group, if it has one.
func acquireJobConcurrency(ctx context.Context, rc *RunContext) (context.Context, context.CancelFunc) {
	noop := func() {}
	if rc.Run == nil || rc.Run.Job() == nil {
		return ctx, noop
	}
	return acquireGroup(ctx, rc, rc.Run.Job().Concurrency)
}

type heldGroup string

func acquireGroup(ctx context.Context, rc *RunContext, conc *model.Concurrency) (context.Context, context.CancelFunc) {
	noop := func() {}
	if conc == nil || conc.Group == "" {
		return ctx, noop
	}
	cc := common.GetConcurrencyController(ctx)
	if cc == nil {
		return ctx, noop
	}
	eval := rc.NewExpressionEvaluator(ctx)
	group := eval.Interpolate(ctx, conc.Group)
	key := heldGroup(strings.ToLower(group))
	if ctx.Value(key) != nil {
		// A nested job cannot wait for its own ancestor to finish.
		child, cancel := context.WithCancelCause(ctx)
		cancel(errors.Join(context.Canceled, fmt.Errorf("concurrency group %q already held by caller", group)))
		return child, noop
	}
	return cc.Acquire(context.WithValue(ctx, key, true), group, conc.CancelInProgress, conc.Queue)
}

func evaluateJobTimeout(ctx context.Context, rc *RunContext) (context.Context, context.CancelFunc) {
	noop := func() {}
	if rc == nil || rc.Run == nil {
		return ctx, noop
	}
	job := rc.Run.Job()
	if job == nil || job.TimeoutMinutes == "" {
		return ctx, noop
	}
	eval := rc.NewExpressionEvaluator(ctx)
	timeout := eval.Interpolate(ctx, job.TimeoutMinutes)
	if timeout == "" {
		return ctx, noop
	}
	minutes, err := strconv.ParseInt(timeout, 10, 64)
	if err != nil || minutes <= 0 {
		return ctx, noop
	}
	return context.WithTimeout(ctx, time.Duration(minutes)*time.Minute)
}

type summaryBatch struct {
	mu       sync.Mutex
	sections map[string]string
}
type summaryBatchKey struct{}
type summaryPathKey struct{}

// Pass the declaration order through reusable workflow calls. A job may
// finish before its predecessors without changing the final file order.
func summaryPosition(ctx context.Context, indices ...int) context.Context {
	if ctx.Value(summaryBatchKey{}) == nil {
		return ctx
	}
	prefix, _ := ctx.Value(summaryPathKey{}).(string)
	for _, i := range indices {
		prefix += fmt.Sprintf("/%010d", i)
	}
	return context.WithValue(ctx, summaryPathKey{}, prefix)
}

func withSummaryFile(path string, run common.Executor) common.Executor {
	return func(ctx context.Context) error {
		if path == "" || ctx.Value(summaryBatchKey{}) != nil {
			return run(ctx)
		}
		batch := &summaryBatch{sections: map[string]string{}}
		err := run(context.WithValue(ctx, summaryBatchKey{}, batch))
		var body strings.Builder
		for _, key := range slices.Sorted(maps.Keys(batch.sections)) {
			body.WriteString(batch.sections[key])
		}
		if writeErr := writeSummary(path, body.String()); writeErr != nil {
			return errors.Join(err, fmt.Errorf("publish step summaries: %w", writeErr))
		}
		return err
	}
}

func writeSummary(path, body string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".step-summary-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.WriteString(body)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func printStepSummaries(ctx context.Context, rc *RunContext) {
	if rc == nil || len(rc.stepSummaries) == 0 {
		return
	}
	logger := common.Logger(ctx)
	logger.Infof("---- Step summaries ----")
	var aggregated strings.Builder
	ids := rc.summaryOrder
	if len(ids) == 0 {
		ids = slices.Sorted(maps.Keys(rc.stepSummaries))
	}
	for _, stepID := range ids {
		body := rc.stepSummaries[stepID]
		if strings.TrimSpace(body) == "" {
			continue
		}
		logger.Infof("[%s]\n%s", stepID, body)
		aggregated.WriteString("## ")
		aggregated.WriteString(stepID)
		aggregated.WriteString("\n\n")
		aggregated.WriteString(body)
		aggregated.WriteString("\n\n")
	}
	if rc.Config != nil && rc.Config.StepSummaryFile != "" && aggregated.Len() > 0 {
		if batch, ok := ctx.Value(summaryBatchKey{}).(*summaryBatch); ok {
			key, _ := ctx.Value(summaryPathKey{}).(string)
			batch.mu.Lock()
			batch.sections[key] = "# " + rc.Name + "\n\n" + aggregated.String()
			batch.mu.Unlock()
			return
		}
		if err := writeSummary(rc.Config.StepSummaryFile, aggregated.String()); err != nil {
			logger.Warningf("failed to write step summary file %s: %v", rc.Config.StepSummaryFile, err)
		} else {
			logger.Infof("Wrote step summaries to %s", rc.Config.StepSummaryFile)
		}
	}
}

func setJobResult(ctx context.Context, info jobInfo, rc *RunContext, success bool) {
	logger := common.Logger(ctx)
	job := rc.Run.Job()
	jobResult := "success"

	if !success {
		jobResult = "failure"
		if job != nil {
			eval := rc.NewExpressionEvaluator(ctx)
			coe := eval.Interpolate(ctx, job.ContinueOnError)
			if strings.EqualFold(coe, "true") {
				jobResult = "success"
				logger.Infof("Job '%s' failed but continue-on-error is set; treating as success", rc.JobName)
			}
		}
	}

	info.result(jobResult)

	jobResultMessage := "succeeded"
	if jobResult != "success" {
		jobResultMessage = "failed"
	}
	logger.WithField("jobResult", jobResult).Infof("\U0001F3C1  Job %s", jobResultMessage)
}

func setJobOutputs(ctx context.Context, rc *RunContext) {
	if rc.caller != nil {
		// map outputs for reusable workflows
		callerOutputs := make(map[string]string)

		ee := rc.NewExpressionEvaluator(ctx)

		for k, v := range rc.Run.Workflow.WorkflowCallConfig().Outputs {
			callerOutputs[k] = ee.Interpolate(ctx, ee.Interpolate(ctx, v.Value))
		}

		rc.caller.runContext.Run.Job().Outputs = callerOutputs
	}
}

func useStepLogger(rc *RunContext, stepModel *model.Step, stage stepStage, executor common.Executor) common.Executor {
	return func(ctx context.Context) error {
		ctx = withStepLogger(ctx, stepModel.ID, rc.ExprEval.Interpolate(ctx, stepModel.String()), stage.String())

		rawLogger := common.Logger(ctx).WithField("raw_output", true)
		logWriter := common.NewLineWriter(rc.commandHandler(ctx), func(s string) bool {
			if rc.Config.LogOutput {
				rawLogger.Infof("%s", s)
			} else {
				rawLogger.Debugf("%s", s)
			}
			return true
		})

		oldout, olderr := rc.JobContainer.ReplaceLogWriter(logWriter, logWriter)
		defer rc.JobContainer.ReplaceLogWriter(oldout, olderr)

		return executor(ctx)
	}
}
