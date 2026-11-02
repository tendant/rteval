// Package judge implements the model-judge oracle (design §16):
//
//   - judge:
//     id: switched_city              # names the verdict and its metric judge_<id>
//     rubric: After the correction the agent talks about New York.
//     blocking: false                # default: advisory, never decides the outcome
//
// The judge reads the run's conversation (user inputs and the agent's
// text) and the rubric, and answers with a verdict. Which model judges is
// not the scenario's business: the run picks a judge target (--judge).
// Without one the oracle SKIPs, unless the artifact already holds its
// verdict, which replay reuses.
package judge

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/tendant/rteval/artifact"
	"github.com/tendant/rteval/core/oracle"
	"github.com/tendant/rteval/core/result"
	"github.com/tendant/rteval/core/scenario"
	"github.com/tendant/rteval/core/timeline"
)

// Kind is the oracle kind.
const Kind = "judge"

// PromptVersion names the prompt template; change it with the template.
const PromptVersion = "judge-v1"

const promptTemplate = `You are grading a conversation between a user and a voice agent against a rubric.

Rubric:
{{rubric}}

Conversation:
{{conversation}}

Judge only what the rubric asks. Answer with a single JSON object and nothing else:
{"verdict": "pass" or "fail", "score": a number from 0 to 1, "reason": "one sentence"}`

// Register adds the judge oracle to r.
func Register(r *oracle.Registry) { r.Register(Kind, newJudge) }

type params struct {
	ID       string `yaml:"id"`
	Rubric   string `yaml:"rubric"`
	Blocking bool   `yaml:"blocking"`
}

var idRE = regexp.MustCompile(`^[a-z0-9_]+$`)

type judgeOracle struct{ p params }

func newJudge(decl scenario.Oracle) (oracle.Oracle, error) {
	var p params
	if err := decl.Decode(&p); err != nil {
		return nil, err
	}
	if !idRE.MatchString(p.ID) {
		return nil, fmt.Errorf("id: %q must be lower-case letters, digits and _", p.ID)
	}
	p.Rubric = strings.TrimSpace(p.Rubric)
	if p.Rubric == "" {
		return nil, fmt.Errorf("rubric is required")
	}
	return &judgeOracle{p: p}, nil
}

func (o *judgeOracle) Name() string { return "judge(" + o.p.ID + ")" }

// PromptSHA identifies the question asked, independent of the run: the
// template and the rubric.
func (o *judgeOracle) PromptSHA() string {
	h := sha256.Sum256([]byte(PromptVersion + "\x00" + promptTemplate + "\x00" + o.p.Rubric))
	return hex.EncodeToString(h[:])[:12]
}

// Prompt renders the question for a conversation.
func (o *judgeOracle) Prompt(turns []timeline.Turn) string {
	var conv strings.Builder
	for _, t := range turns {
		role := "User"
		if t.Role == "agent" {
			role = "Agent"
		}
		fmt.Fprintf(&conv, "%s: %s\n", role, t.Text)
	}
	if conv.Len() == 0 {
		conv.WriteString("(nothing was said)\n")
	}
	r := strings.NewReplacer("{{rubric}}", o.p.Rubric, "{{conversation}}", strings.TrimRight(conv.String(), "\n"))
	return r.Replace(promptTemplate)
}

func (o *judgeOracle) Evaluate(in oracle.Input) result.OracleResult {
	res := result.OracleResult{Name: o.Name(), Advisory: !o.p.Blocking}
	if in.Judge == nil {
		if stored, ok := o.stored(in.RunDir); ok {
			stored.Advisory = !o.p.Blocking
			stored.Measured["reused"] = true
			return stored
		}
		res.Outcome = result.SKIP
		res.Reason = "no judge chosen (--judge)"
		return res
	}
	ident := in.Judge.Identity()
	res.Measured = map[string]any{"judge": ident["target"], "prompt_version": PromptVersion, "prompt_sha": o.PromptSHA()}
	if m := ident["model"]; m != "" {
		res.Measured["model"] = m
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	answer, err := in.Judge.Ask(ctx, o.Prompt(timeline.Conversation(in.Records)))
	if err != nil {
		res.Outcome = result.ERROR
		res.Reason = "judge: " + err.Error()
		return res
	}
	v, err := parseVerdict(answer)
	if err != nil {
		res.Outcome = result.ERROR
		res.Reason = fmt.Sprintf("judge answer: %v: %q", err, answer)
		return res
	}
	res.Measured["verdict"] = v.Verdict
	res.Measured["score"] = v.Score
	res.Measured["metric"] = "judge_" + o.p.ID
	res.Reason = v.Reason
	if v.Verdict == "pass" {
		res.Outcome = result.PASS
		res.Measured["value"] = 1.0
	} else {
		res.Outcome = result.FAIL
		res.Measured["value"] = 0.0
	}
	return res
}

// stored returns this oracle's verdict from the artifact's result.json, if
// a judge produced one when the run was made for the same question (the
// same prompt_sha: a reworded rubric is a different question).
func (o *judgeOracle) stored(runDir string) (result.OracleResult, bool) {
	if runDir == "" {
		return result.OracleResult{}, false
	}
	b, err := os.ReadFile(filepath.Join(runDir, artifact.ResultFile))
	if err != nil {
		return result.OracleResult{}, false
	}
	var prev result.ScenarioResult
	if json.Unmarshal(b, &prev) != nil {
		return result.OracleResult{}, false
	}
	for _, r := range prev.Oracles {
		if r.Name == o.Name() && r.Measured["verdict"] != nil && r.Measured["prompt_sha"] == o.PromptSHA() {
			return r, true
		}
	}
	return result.OracleResult{}, false
}

type verdict struct {
	Verdict string  `json:"verdict"`
	Score   float64 `json:"score"`
	Reason  string  `json:"reason"`
}

// parseVerdict reads the JSON object in a judge's answer, tolerating
// surrounding prose or a code fence.
func parseVerdict(answer string) (verdict, error) {
	var v verdict
	i, j := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if i < 0 || j < i {
		return v, fmt.Errorf("no JSON object")
	}
	if err := json.Unmarshal([]byte(answer[i:j+1]), &v); err != nil {
		return v, err
	}
	v.Verdict = strings.ToLower(strings.TrimSpace(v.Verdict))
	if v.Verdict != "pass" && v.Verdict != "fail" {
		return v, fmt.Errorf("verdict %q is not pass or fail", v.Verdict)
	}
	if v.Score < 0 || v.Score > 1 {
		return v, fmt.Errorf("score %g is outside [0, 1]", v.Score)
	}
	return v, nil
}
