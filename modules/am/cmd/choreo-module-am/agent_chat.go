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
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wso2/wso2-cli/modules/am/internal/agentmanager"
	"github.com/wso2/wso2-cli/sdk/module"
	"github.com/wso2/wso2-cli/sdk/problem"
	"github.com/wso2/wso2-cli/sdk/result"
)

// ChatSchema identifies one message to an agent and its reply.
const ChatSchema = "am.agentChat/v1"

// chatFields are a chat's fields, in display order.
var chatFields = []string{"agent", "environment", "endpoint", "session", "reply", NextField}

// chatPath is the route a chat agent answers under its endpoint, the one the
// console's Try It posts to.
const chatPath = "/chat"

// keyPropagationDelay and keyPropagationWindow are how often, and for how
// long, a message is sent again with the same test key while the gateway
// refuses it. A new key reaches the gateway some time after it is issued:
// the console retries once after 2 s (AgentChat.tsx,
// TEST_KEY_PROPAGATION_RETRY_DELAY_MS), which dev outlasted. Running the
// command again would not help, since each run issues a new key and starts
// the wait over, so one run waits it out.
var (
	keyPropagationDelay  = 3 * time.Second
	keyPropagationWindow = 45 * time.Second
)

// upstreamRetryDelay and upstreamRetryWindow are how often, and for how long,
// a message is sent again while the agent's gateway answers that it cannot
// reach the agent. Agent Manager reports a deployment running once its
// gateway route is in place, but a redeploy then replaces the agent's pod,
// once for each binding it changed, and on dev the last one took a further
// two minutes to pull its image and start; until it does, the gateway answers
// 503. Tests shorten them.
var (
	upstreamRetryDelay  = 5 * time.Second
	upstreamRetryWindow = 2 * time.Minute
)

// chatDeadline is what chat declares to the shell: a wait for its test key,
// a wait for the gateway to reach the agent, and the reply itself, each
// bounded on its own.
const chatDeadline = 6 * time.Minute

// upstreamWords are what Envoy, which the agent's gateway runs on, answers
// when it has no agent to pass a request to.
var upstreamWords = []string{"upstream connect error", "no healthy upstream", "upstream request timeout"}

// upstreamNeverReached reports whether answer is the gateway saying the
// request never reached the agent: upstreamUnreachable without a 504. A 504
// ("upstream request timeout") comes after the agent got the request and was
// slow to answer, so a message is not sent again on one: the agent could
// handle it twice. A probe, which changes nothing, still waits a 504 out.
func upstreamNeverReached(answer agentmanager.Answer) bool {
	return answer.Status != http.StatusGatewayTimeout && upstreamUnreachable(answer)
}

// upstreamUnreachable reports whether answer is the agent's gateway saying it
// cannot reach the agent, rather than the agent's own answer: a 502, 503 or
// 504 in Envoy's words, or in any words but JSON. An agent's own refusal, a
// 503 included, comes as JSON from its framework, and is the agent's to
// report, not a moment to wait out.
func upstreamUnreachable(answer agentmanager.Answer) bool {
	switch answer.Status {
	case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
	default:
		return false
	}
	body := strings.ToLower(string(answer.Body))
	for _, words := range upstreamWords {
		if strings.Contains(body, words) {
			return true
		}
	}
	return !json.Valid(answer.Body)
}

// throughGateway calls send until the agent's gateway lets the request
// through to the agent, and returns the last answer. It calls again every
// keyPropagationDelay while the gateway refuses a test key just issued, for
// keyPropagationWindow when keyed, and every upstreamRetryDelay while the
// gateway cannot reach the agent, until upstreamLimit has passed. It is the
// one retry policy chat and a deploy's wait share; anything else, an error
// included, is returned at once.
func throughGateway(ctx context.Context, keyed bool, upstreamLimit time.Duration,
	waitOut func(agentmanager.Answer) bool, send func() (agentmanager.Answer, error)) (agentmanager.Answer, error) {
	start := time.Now()
	for {
		answer, err := send()
		if err != nil {
			return answer, err
		}
		var delay, limit time.Duration
		switch {
		case keyed && answer.Status == http.StatusUnauthorized:
			delay, limit = keyPropagationDelay, keyPropagationWindow
		case waitOut(answer):
			delay, limit = upstreamRetryDelay, upstreamLimit
		default:
			return answer, nil
		}
		if time.Since(start)+delay > limit {
			return answer, nil
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return answer, ctx.Err()
		case <-timer.C:
		}
	}
}

// excerptLength bounds how much of a refused answer a refusal quotes.
const excerptLength = 300

// chatFlags are agent chat's flags.
type chatFlags struct {
	projectFlag
	message string
	session string
	env     string
}

func (f *chatFlags) bind(command *cobra.Command) {
	f.projectFlag.bind(command)
	flags := command.Flags()
	flags.StringVar(&f.message, "message", "", "The message to send the agent.")
	flags.StringVar(&f.session, "session", "",
		"The conversation to continue, as an earlier reply's session names it. Defaults to a new one.")
	flags.StringVar(&f.env, "env", "",
		"The environment whose deployment to talk to. Defaults to where the project's pipeline starts.")
}

// issuedKey is the test API key Agent Manager issues for the caller.
type issuedKey struct {
	APIKey           string `json:"apiKey"`
	GatewayConnected *bool  `json:"gatewayConnected"`
}

// newSession is a conversation id for a chat that names none, as the
// console makes one per conversation.
func newSession() string {
	random := make([]byte, 16)
	_, _ = rand.Read(random)
	return hex.EncodeToString(random)
}

// agentChat answers "choreo am agent chat <agent> --message <text>".
//
// It sends one message to a chat agent the way the console's Try It does: it
// asks Agent Manager for the caller's test API key for the environment, then
// posts {session_id, message, context} to the agent's endpoint with the key
// in X-API-Key. The key is never shown.
func agentChat(command *cobra.Command, flags *chatFlags) module.Handler {
	return func(ctx context.Context, request module.Request) (result.Result, error) {
		agentName, err := exactlyOneArgument(command.Flags().Args(), "name the agent to send a message to",
			"choreo am agent list", "Run choreo am agent chat <agent> --message <text>.")
		if err != nil {
			return result.Result{}, err
		}
		if strings.TrimSpace(flags.message) == "" {
			return result.Result{}, usageProblem("--message is empty, so there is nothing to send",
				"Run choreo am agent chat "+agentName+" --message <text>.")
		}
		project, err := flags.resolve(request)
		if err != nil {
			return result.Result{}, err
		}
		client, err := clientFor(ctx, request)
		if err != nil {
			return result.Result{}, err
		}
		found, err := readAgent(ctx, client, request, project, agentName)
		if err != nil {
			return result.Result{}, err
		}
		show := "choreo am agent deployment show " + agentName + " --project " + project
		if kind := found.interfaceName(); kind != "chat" {
			return result.Result{}, problem.New(problem.CategoryUsage, "am.not_chat_agent",
				"the agent "+agentName+" is a "+kind+" agent, and only a chat agent answers a message on "+
					chatPath).
				WithRecovery("Run " + show + " to see its endpoint, and call it as its own API expects.")
		}
		environment := flags.env
		if environment == "" {
			if environment, err = entryEnvironment(ctx, client, request, project, ""); err != nil {
				return result.Result{}, err
			}
		}
		endpoint, err := chatEndpoint(ctx, client, request, project, agentName, environment)
		if err != nil {
			return result.Result{}, err
		}
		key, err := issueTestKey(ctx, client, request, project, agentName, environment)
		if err != nil {
			return result.Result{}, err
		}
		session := flags.session
		if session == "" {
			session = newSession()
		}
		body := map[string]any{"session_id": session, "message": flags.message, "context": map[string]any{}}
		answer, err := throughGateway(ctx, true, upstreamRetryWindow, upstreamNeverReached,
			func() (agentmanager.Answer, error) {
				return agentmanager.Send(ctx, nil, endpoint, key.APIKey, body)
			})
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result.Result{}, ctxErr
		}
		if err != nil {
			return result.Result{}, problem.New(problem.CategoryUnreachable, "am.unreachable",
				"the agent "+agentName+" could not be reached at "+endpoint).
				WithRecovery("Check that this machine can reach that URL, then run " + show + " --env " + environment +
					" to see whether it still runs.")
		}
		if answer.Status < 200 || answer.Status > 299 {
			return result.Result{}, chatRefused(agentName, endpoint, " --project "+project+" --env "+environment, answer, key)
		}
		reply, replySession := readReply(answer)
		if replySession != "" {
			session = replySession
		}
		return result.New(ChatSchema).
			With("agent", "Agent", agentName).
			With("environment", "Environment", environment).
			With("endpoint", "Endpoint", endpoint).
			With("session", "Session", session).
			With("reply", "Reply", orDash(reply)).
			With(NextField, "Next", "Run choreo am agent chat "+agentName+" --project "+project+" --env "+
				environment+" --session "+session+" --message <text> to continue this conversation."), nil
	}
}

// chatEndpoint is the URL a chat message to the agent goes to in the
// environment: its first endpoint's, as the console's Try It picks, under
// chatPath. An agent that is not running there has none to answer.
func chatEndpoint(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	environment string) (string, error) {
	deployments, err := readDeployments(ctx, client, request, project, agentName)
	if err != nil {
		return "", err
	}
	show := "Run choreo am agent deployment show " + agentName + " --project " + project + " --env " + environment +
		" to see where it stands."
	d, deployed := deployments[environment]
	if !deployed {
		return "", problem.New(problem.CategoryUsage, "am.agent_not_running",
			"the agent "+agentName+" is not deployed in "+environment).
			WithRecovery(show)
	}
	if state, reason := judge(&d, nil); state != stateRunning {
		words := "the agent " + agentName + " is " + state + " in " + environment
		if reason != "" {
			words += ": " + reason
		}
		return "", problem.New(problem.CategoryUsage, "am.agent_not_running", words).WithRecovery(show)
	}
	if len(d.Endpoints) == 0 || d.Endpoints[0].URL == "" {
		return "", problem.New(problem.CategoryProductService, "am.agent_not_running",
			"the agent "+agentName+" runs in "+environment+", but AI & Agent Management reports no endpoint for it").
			WithRecovery(show)
	}
	return strings.TrimSuffix(d.Endpoints[0].URL, "/") + chatPath, nil
}

// issueTestKey asks Agent Manager for the caller's test API key for the
// agent in the environment. It issues a new one each time and replaces the
// caller's previous one; the key expires on its own after a few minutes.
func issueTestKey(ctx context.Context, client agentmanager.Client, request module.Request, project, agentName,
	environment string) (issuedKey, error) {
	var key issuedKey
	path := agentPath(request, project, agentName) + "/environments/" + url.PathEscape(environment) +
		"/api-keys/test"
	if err := client.Post(ctx, path, nil, &key); err != nil {
		return issuedKey{}, callFailed(err, "issue a test API key for the agent "+agentName+" in "+environment,
			request.Context.Endpoint, agentListRecovery(project))
	}
	if key.APIKey == "" {
		return issuedKey{}, problem.New(problem.CategoryProductService, "am.product_failed",
			"AI & Agent Management issued no test API key for the agent "+agentName+" in "+environment).
			WithRecovery("Retry in a moment. If it persists, report it to the AI & Agent Management team.")
	}
	return key, nil
}

// chatRefused states an agent's refusal of a message, quoting the start of
// what it answered. The key is not quoted: the answer is the agent's, and the
// key was only ever in the request.
// chatRefused states an answer that is not the agent's reply. scope is the
// --project and --env the chat went to, which every command it names carries,
// so the user looks where the message went rather than where the pipeline
// starts.
func chatRefused(agentName, endpoint, scope string, answer agentmanager.Answer, key issuedKey) error {
	show := "choreo am agent deployment show " + agentName + scope
	logs := "choreo am agent logs " + agentName + scope
	excerpt := strings.TrimSpace(string(answer.Body))
	if len(excerpt) > excerptLength {
		excerpt = excerpt[:excerptLength] + "..."
	}
	if key.APIKey != "" {
		excerpt = strings.ReplaceAll(excerpt, key.APIKey, "<redacted>")
	}
	words := "the agent " + agentName + " at " + endpoint + " answered " + strconv.Itoa(answer.Status)
	if excerpt != "" {
		words += ": " + excerpt
	}
	recovery := "Run " + show + " to see whether it runs, then " + logs + " to see what it logged."
	if answer.Status == http.StatusGatewayTimeout && upstreamUnreachable(answer) {
		recovery = "The agent got the message but did not answer in time, and may still act on it, so it was " +
			"not sent again. Run " + logs + " to see what it did before you send it again."
	} else if upstreamUnreachable(answer) {
		recovery = "The agent's gateway could not reach the agent within " + upstreamRetryWindow.String() +
			"; a deploy may still be starting it. Run " + show + " and " + logs + " to see whether it started, " +
			"then run this command again."
	}
	if answer.Status == http.StatusUnauthorized {
		recovery = "The agent's gateway did not accept the test API key within " + keyPropagationWindow.String() +
			". Run " + show + " to check its gateway status, then run this command again."
		if key.GatewayConnected != nil && !*key.GatewayConnected {
			recovery = "The agent's gateway is not connected, so it has not loaded the test API key. Run this " +
				"command again once the gateway reconnects."
		}
	}
	return problem.New(problem.CategoryProductService, "am.chat_failed", words).WithRecovery(recovery)
}

// readReply is the agent's reply and the session it answered in. A chat
// agent answers {"response": ..., "session_id": ...}; any other answer is
// shown as it came, so nothing the agent said is lost.
func readReply(answer agentmanager.Answer) (string, string) {
	var shaped struct {
		Response  *string `json:"response"`
		SessionID string  `json:"session_id"`
	}
	if err := json.Unmarshal(answer.Body, &shaped); err == nil && shaped.Response != nil {
		return *shaped.Response, shaped.SessionID
	}
	return strings.TrimSpace(string(answer.Body)), ""
}
