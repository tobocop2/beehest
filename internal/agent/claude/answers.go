package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/tobocop2/beehest/internal/agent"
)

// syntheticModel is the model of an entry that the CLI writes itself, with no call to the provider.
const syntheticModel = "<synthetic>"

// transcriptEntry is the part of a transcript line that the count of the answers reads.
type transcriptEntry struct {
	Type      string    `json:"type"`
	Subtype   string    `json:"subtype"`
	Sidechain bool      `json:"isSidechain"`
	Compact   bool      `json:"isCompactSummary"`
	Timestamp time.Time `json:"timestamp"`
	Message   struct {
		ID    string         `json:"id"`
		Model string         `json:"model"`
		Stop  *string        `json:"stop_reason"`
		Usage map[string]any `json:"usage"`
	} `json:"message"`
}

// answerTally collects the answers of a transcript.
type answerTally struct {
	since time.Time
	// usage is the last usage of each answer by its message id, and final holds the ids whose answer has a stop reason. The CLI writes a line for each
	// content block, all with the id of the answer, and the output count of an answer is final only with its stop reason.
	usage  map[string]map[string]any
	final  map[string]bool
	models map[string]bool
	// awaited is true when the last entry is a message to the model, so an answer was still to come. left is true when the file holds work that the count leaves out.
	awaited, left bool
}

// sessionAnswers counts the answers of the session from since on, from the transcript file that the CLI writes in the config folder.
// The file is found by the session id in any project folder, because the folder of a run can be gone.
func sessionAnswers(configDir, session string, since time.Time) agent.Answers {
	if session == "" || session == "." || session == ".." || session != filepath.Base(session) {
		return agent.Answers{}
	}

	since = since.Truncate(time.Millisecond)
	projects := filepath.Join(configDir, "projects")
	folders, _ := os.ReadDir(projects) //nolint:errcheck // no folder means no transcript

	for _, folder := range folders {
		base := filepath.Join(projects, folder.Name(), session)

		file, err := os.Open(base + ".jsonl") //nolint:gosec // a transcript under the config folder of the runner, named by a plain session id
		if err != nil {
			continue
		}

		defer file.Close()

		return tallyOf(file, base, since)
	}

	return agent.Answers{}
}

// tallyOf counts the answers of the open transcript of the session at base.
func tallyOf(file io.Reader, base string, since time.Time) agent.Answers {
	tally := &answerTally{since: since, usage: map[string]map[string]any{}, final: map[string]bool{}, models: map[string]bool{}}
	tally.left = subagentsWrote(filepath.Join(base, "subagents"), since)
	tally.read(file)

	return tally.answers()
}

// subagentsWrote says whether a subagent of the session wrote its own transcript since the time.
func subagentsWrote(dir string, since time.Time) bool {
	files, _ := os.ReadDir(dir) //nolint:errcheck // no folder means no subagent

	for _, file := range files {
		if info, err := file.Info(); err != nil || !info.ModTime().Before(since) {
			return true
		}
	}

	return false
}

func (t *answerTally) read(file io.Reader) {
	lines := bufio.NewReader(file)

	for {
		line, err := lines.ReadBytes('\n')
		if len(line) > 0 {
			t.add(line)
		}

		if err != nil {
			t.left = t.left || !errors.Is(err, io.EOF)

			return
		}
	}
}

// add counts one line. A line that cannot be read, such as one that a kill cut, can hide an answer.
func (t *answerTally) add(line []byte) {
	var entry transcriptEntry

	if err := json.Unmarshal(line, &entry); err != nil {
		t.left = true

		return
	}

	if entry.Timestamp.Before(t.since) {
		return
	}

	switch {
	case entry.Sidechain || entry.Compact || entry.Type == systemType && entry.Subtype == "compact_boundary":
		t.left = true // a subagent answer, or a summary of the session, whose call has no line with its tokens
	case entry.Type == userType:
		t.awaited = true
	case entry.Type == assistantType:
		t.answer(entry)
	}
}

// answer takes a line of an answer.
func (t *answerTally) answer(entry transcriptEntry) {
	t.awaited = false

	if entry.Message.Model != syntheticModel {
		t.usage[entry.Message.ID] = entry.Message.Usage
		t.models[entry.Message.Model] = true
		t.final[entry.Message.ID] = t.final[entry.Message.ID] || entry.Message.Stop != nil
	}
}

func (t *answerTally) answers() agent.Answers {
	// One price covers the count, so answers of two models leave it not whole.
	found := agent.Answers{Found: len(t.usage) > 0, Whole: len(t.models) == 1 && !t.awaited && !t.left}
	if len(t.models) == 1 {
		for model := range t.models {
			found.Model = model
		}
	}

	for id, usage := range t.usage {
		cached := usageCount(usage, "cache_read_input_tokens")
		found.Tokens = found.Tokens.Add(agent.Tokens{
			Input:       usageCount(usage, "input_tokens") + cached + usageCount(usage, "cache_creation_input_tokens"),
			CachedInput: cached,
			Output:      usageCount(usage, "output_tokens"),
		})
		found.Whole = found.Whole && t.final[id]
		found.WriteSurcharge += writeSurcharge(usage)
	}

	return found
}

// shortWritesPerInput is the number of tokens of a 5-minute cache write that together cost one input token more than their count.
const shortWritesPerInput = 4

// writeSurcharge is the input tokens that the cache writes of an answer cost on top of their count: a write that lives 5 minutes costs 1.25 times
// an input token, and a write that lives 1 hour costs 2 times. A write that names no lifetime counts as 1 hour. A part of a token rounds up.
func writeSurcharge(usage map[string]any) int64 {
	split, _ := usage["cache_creation"].(map[string]any) //nolint:errcheck // no split leaves every write at 1 hour
	short := usageCount(split, "ephemeral_5m_input_tokens")
	long := max(usageCount(usage, "cache_creation_input_tokens")-short, usageCount(split, "ephemeral_1h_input_tokens"))

	return (short+shortWritesPerInput-1)/shortWritesPerInput + long
}
