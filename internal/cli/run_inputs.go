package cli

import (
	"context"
	"strconv"
	"time"

	log "github.com/sirupsen/logrus"

	"github.com/oimiragieo/gotcontext-actions/internal/common"
	"github.com/oimiragieo/gotcontext-actions/internal/gh"
	"github.com/oimiragieo/gotcontext-actions/internal/model"
)

// A local or remote invocation gets one snapshot of the plan and input files.
type workflowRun struct {
	plan                        *model.Plan
	eventName                   string
	eventData                   []byte
	envs, inputs, secrets, vars map[string]string
}

func (run *workflowRun) loadInputs(ctx context.Context, input *Input) error {
	log.Debugf("Loading environment from %s", input.Envfile())
	run.envs = parseEnvs(input.envs)
	if err := readProjectEnvs(input.Workdir(), input.Envfile(), run.envs, false); err != nil {
		return err
	}

	log.Debugf("Loading action inputs from %s", input.Inputfile())
	run.inputs = parseEnvs(input.inputs)
	if err := readProjectEnvs(input.Workdir(), input.Inputfile(), run.inputs, false); err != nil {
		return err
	}

	log.Debugf("Loading secrets from %s", input.Secretfile())
	var err error
	run.secrets, err = newSecrets(input.secrets)
	if err != nil {
		return err
	}
	if err := readProjectEnvs(input.Workdir(), input.Secretfile(), run.secrets, true); err != nil {
		return err
	}

	if _, hasGitHubToken := run.secrets["GITHUB_TOKEN"]; !hasGitHubToken {
		ctx, cancel := common.EarlyCancelContext(ctx)
		defer cancel()
		run.secrets["GITHUB_TOKEN"], _ = gh.GetToken(ctx, "")
	}

	log.Debugf("Loading vars from %s", input.Varfile())
	// Artifacts are stored per run id, so a shared default would mix artifacts from unrelated runs.
	if run.envs["GITHUB_RUN_ID"] == "" {
		run.envs["GITHUB_RUN_ID"] = strconv.FormatInt(time.Now().UnixMicro(), 10)
	} else if _, err := common.ParseRunID(run.envs["GITHUB_RUN_ID"]); err != nil {
		return err
	}

	run.vars, err = newSecrets(input.vars)
	if err != nil {
		return err
	}
	return readProjectEnvs(input.Workdir(), input.Varfile(), run.vars, false)
}
