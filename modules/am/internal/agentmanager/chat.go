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

package agentmanager

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// chatTimeout bounds one message to an agent. An agent's answer is a model
// call and the tool calls it makes, which take far longer than an API read.
const chatTimeout = 100 * time.Second

// probeTimeout bounds one probe of an agent's endpoint. A probe asks for
// nothing the agent has to work out, so it answers as fast as an API read.
const probeTimeout = 30 * time.Second

// chatResponseLimit bounds what is read of an agent's answer.
const chatResponseLimit = 1 << 20

// Answer is what an agent's endpoint said to one message.
type Answer struct {
	// Status is the HTTP status the endpoint answered with.
	Status int
	// ContentType is the answer's media type, as the endpoint stated it.
	ContentType string
	// Body is the answer as read, at most chatResponseLimit bytes.
	Body []byte
}

// Send posts body, as JSON, to an agent's endpoint at url, with the agent's
// API key in X-API-Key, the header the gateway in front of the agent checks.
//
// The platform token is never sent: the endpoint is the agent's own code,
// behind its gateway, and the key is all it is owed. A refusal is returned
// as an Answer, not an error, since what the agent said is the report.
func Send(ctx context.Context, httpClient *http.Client, url, apiKey string, body any) (Answer, error) {
	encoded, err := json.Marshal(body)
	if err != nil {
		return Answer{}, fmt.Errorf("agentmanager: encoding the message: %w", err)
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: chatTimeout}
	}
	return exchange(ctx, httpClient, http.MethodPost, url, apiKey, bytes.NewReader(encoded))
}

// Probe sends a GET to an agent's endpoint at url, with the agent's API key
// in X-API-Key when there is one, and returns what came back. It is how a
// wait learns whether the gateway reaches the agent: a GET carries no
// message, so it starts no conversation and no model call, and the gateway
// passes every GET under the endpoint through to the agent. As with Send,
// any status is an Answer; only a request that got no answer is an error.
func Probe(ctx context.Context, httpClient *http.Client, url, apiKey string) (Answer, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: probeTimeout}
	}
	return exchange(ctx, httpClient, http.MethodGet, url, apiKey, nil)
}

// exchange makes one request to an agent's endpoint and reads its answer.
func exchange(ctx context.Context, httpClient *http.Client, method, url, apiKey string,
	body io.Reader) (Answer, error) {
	request, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return Answer{}, fmt.Errorf("agentmanager: building the request to the agent: %w", err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	request.Header.Set("Accept", "application/json")
	if apiKey != "" {
		request.Header.Set("X-API-Key", apiKey)
	}
	answer, err := httpClient.Do(request)
	if err != nil {
		return Answer{}, fmt.Errorf("agentmanager: calling the agent: %w", err)
	}
	defer func() { _ = answer.Body.Close() }()
	read, err := io.ReadAll(io.LimitReader(answer.Body, chatResponseLimit))
	if err != nil {
		return Answer{}, fmt.Errorf("agentmanager: reading the agent's answer: %w", err)
	}
	return Answer{Status: answer.StatusCode, ContentType: answer.Header.Get("Content-Type"), Body: read}, nil
}
