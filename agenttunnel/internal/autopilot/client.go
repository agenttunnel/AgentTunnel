// Package autopilot turns a piece of work, the user's rules and the models
// available right now into decisions: which flow, which model, and what to do
// when a run fails. A decision model answers; this package asks the questions
// and keeps the guarantees that must not depend on a model's judgment.
//
// The decision model is reached over the System One protocol, POST
// /v1/systemone, which vLLM and llama.cpp both serve, so the daemon embeds no
// model runtime.
package autopilot

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Question is one typed question about the state. Only choice questions are
// asked: Criteria maps each option to what it means.
type Question struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}

// Answer is the option a question drew and the probability behind it.
type Answer struct {
	Choice     string
	Confidence float64
}

// Ask answers a set of questions about one state.
type Ask func(ctx context.Context, state string, questions map[string]Question) (map[string]Answer, error)

// requestTimeout bounds one decision: a turn waits on it, so a server that
// hangs must not hang the turn.
const requestTimeout = 30 * time.Second

// Client asks a System One server. Model is sent as the request's model name.
type Client struct {
	Endpoint string
	Model    string
}

// Ask posts the questions in one request. Every question must come back with
// one of its own options.
func (c Client) Ask(ctx context.Context, state string, questions map[string]Question) (map[string]Answer, error) {
	body, err := json.Marshal(map[string]any{"model": c.Model, "state": state, "questions": questions})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	url := strings.TrimRight(c.Endpoint, "/") + "/v1/systemone"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("decision server: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("decision server: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("decision server: %s: %s", resp.Status, clip(strings.TrimSpace(string(raw)), 300))
	}
	var out struct {
		Answers map[string]struct {
			Choice        string             `json:"choice"`
			Confidence    float64            `json:"confidence"`
			Probabilities map[string]float64 `json:"probabilities"`
		} `json:"answers"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decision server: unreadable reply: %w", err)
	}
	answers := make(map[string]Answer, len(questions))
	for name, q := range questions {
		a, ok := out.Answers[name]
		if _, known := q.Criteria[a.Choice]; !ok || !known {
			return nil, fmt.Errorf("decision server: no usable answer for %q", name)
		}
		confidence := a.Confidence
		if p, ok := a.Probabilities[a.Choice]; ok {
			confidence = p
		}
		answers[name] = Answer{Choice: a.Choice, Confidence: confidence}
	}
	return answers, nil
}
