// Copyright (c) 2026, WSO2 LLC. (https://www.wso2.com).
//
// WSO2 LLC. licenses this file to you under the Apache License,
// Version 2.0 (the "License"); you may not use this file except
// in compliance with the License.
// You may obtain a copy of the License at
//
// http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing,
// software distributed under the License is distributed on an
// "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY
// KIND, either express or implied.  See the License for the
// specific language governing permissions and limitations
// under the License.

package main

import (
	"context"
	"errors"
	"time"

	"github.com/spf13/cobra"
)

// waitDeadline is what the commands that can wait declare to the shell, in
// place of its 30-second default. It is the shell's ceiling.
const waitDeadline = 30 * time.Minute

// readDeadline is what a read declares when one of its calls can outlast the
// shell's 30-second default: long enough for several slow calls, each bounded
// by the client's own timeout.
const readDeadline = 2 * time.Minute

// defaultWaitTimeout and maxWaitTimeout bound --wait-timeout, as intg's do.
// The module stops waiting on its own, comfortably inside waitDeadline, so a
// wait that runs out ends with a problem saying where things stand rather
// than with the shell stopping the module mid-wait.
const (
	defaultWaitTimeout = 15 * time.Minute
	maxWaitTimeout     = 25 * time.Minute
)

// pollInterval is how often a wait asks Agent Manager again. Tests shorten it.
var pollInterval = 5 * time.Second

// failedSettle is how long a deploy's wait lets a failed pod read stand before
// it is the deploy's failure: while a redeploy replaces a pod that restarts,
// such as an agent waiting for its LLM provider, the deployment reads failed
// and then running. Tests change it.
var failedSettle = 90 * time.Second

// errWaitTimeout is a wait that ran out before what it waited for happened.
var errWaitTimeout = errors.New("the wait ran out")

// waitFlags are the --wait and --wait-timeout of a command that can wait.
type waitFlags struct {
	wait    bool
	timeout time.Duration
}

func (f *waitFlags) bind(command *cobra.Command, what string) {
	command.Flags().BoolVar(&f.wait, "wait", false, "Wait until "+what+", and report how it ended.")
	command.Flags().DurationVar(&f.timeout, "wait-timeout", defaultWaitTimeout,
		"How long --wait waits, at most 25m. Defaults to 15m.")
}

// validate refuses a --wait-timeout the module could not honour inside the
// deadline it declares.
func (f *waitFlags) validate() error {
	if !f.wait {
		return nil
	}
	if f.timeout <= 0 || f.timeout > maxWaitTimeout {
		return usageProblem("--wait-timeout "+f.timeout.String()+" is outside what --wait can honour",
			"Give --wait-timeout a duration up to 25m, or leave it out for 15m.")
	}
	return nil
}

// poll asks check every pollInterval until it reports done or an error, or
// until limit has passed, which is errWaitTimeout.
func poll(ctx context.Context, limit time.Duration, check func() (bool, error)) error {
	deadline := time.Now().Add(limit)
	for {
		done, err := check()
		if err != nil || done {
			return err
		}
		if time.Now().Add(pollInterval).After(deadline) {
			return errWaitTimeout
		}
		timer := time.NewTimer(pollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
