package schema

import (
	"errors"
	"fmt"
	"regexp"
)

// Benchmark is what one computer measured one model at. A client's later
// benchmark of the same configuration replaces its earlier one.
type Benchmark struct {
	SchemaVersion int      `json:"schema_version"`
	ClientID      string   `json:"client_id"`
	Model         Model    `json:"model"`
	Runtime       Runtime  `json:"runtime"`
	Hardware      Hardware `json:"hardware"`
	// FileSHA256 is the model file's public checksum, which tells two
	// makers' conversions of one model apart. It is never published.
	FileSHA256 string            `json:"file_sha256,omitempty"`
	Results    []BenchmarkResult `json:"results"`
	AppVersion string            `json:"app_version,omitempty"`
}

// BenchmarkResult is the speed at one kind of question: numbers and fixed
// words only, never a prompt or an answer.
type BenchmarkResult struct {
	// Workload is one of Workloads.
	Workload string `json:"workload"`
	// PromptBand is how much the model read before it answered, and
	// WindowBand the context window it ran with: one of Contexts.
	PromptBand string `json:"prompt_band"`
	WindowBand string `json:"window_band,omitempty"`
	// Speculation is how the model guessed ahead: one of Speculations.
	Speculation string `json:"speculation"`
	// Offload is how much of the model was on the graphics card: one of
	// Offloads.
	Offload         string  `json:"offload"`
	TokensPerSecond float64 `json:"tokens_per_second"`
	// PromptTokensPerSecond is what the prompt was read at.
	PromptTokensPerSecond float64 `json:"prompt_tokens_per_second,omitempty"`
	TTFTMillis            int     `json:"ttft_ms,omitempty"`
	// MemoryMB is the most memory the model took.
	MemoryMB int `json:"memory_mb,omitempty"`
	// Runs is how many measured runs this is the average of, and Failures
	// how many more failed.
	Runs     int `json:"runs"`
	Failures int `json:"failures,omitempty"`
}

var (
	// Workloads are Toskar's built-in ones. A person's own can't be sent.
	Workloads = []string{"coding", "writing", "chat", "reasoning", "summarization", "quick", "long_prompt", "long_chat"}
	// Speculations: none; draft, a second small model; mtp, the model's own
	// prediction head; chat, words already in the chat.
	Speculations = []string{"none", "draft", "mtp", "chat"}
	// Offloads: all of the model on the graphics card, some, or none.
	Offloads = []string{"all", "some", "none"}

	sha256Re = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

// MaxResults is the most results one benchmark may carry.
const MaxResults = 32

// Validate checks a benchmark, rejecting impossible values.
func (b Benchmark) Validate() error {
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	add(validateSetup(b.SchemaVersion, b.ClientID, b.Model, b.Runtime, b.Hardware, b.AppVersion))
	if b.FileSHA256 != "" && !sha256Re.MatchString(b.FileSHA256) {
		add(errors.New("file_sha256 must be 64 lower-case hex characters"))
	}
	if len(b.Results) == 0 || len(b.Results) > MaxResults {
		add(fmt.Errorf("results must have 1 to %d entries", MaxResults))
		return errors.Join(errs...)
	}
	for i, r := range b.Results {
		if err := r.validate(); err != nil {
			add(fmt.Errorf("results[%d]: %w", i, err))
		}
	}
	return errors.Join(errs...)
}

func (r BenchmarkResult) validate() error {
	errs := []error{
		oneOf("workload", r.Workload, Workloads),
		oneOf("prompt_band", r.PromptBand, Contexts),
		oneOf("speculation", r.Speculation, Speculations),
		oneOf("offload", r.Offload, Offloads),
	}
	if r.WindowBand != "" {
		errs = append(errs, oneOf("window_band", r.WindowBand, Contexts))
	}
	if r.TokensPerSecond <= 0 || r.TokensPerSecond > 10000 {
		errs = append(errs, errors.New("tokens_per_second is impossible"))
	}
	if r.PromptTokensPerSecond < 0 || r.PromptTokensPerSecond > 1000000 {
		errs = append(errs, errors.New("prompt_tokens_per_second is impossible"))
	}
	if r.TTFTMillis < 0 || r.TTFTMillis > 3600000 {
		errs = append(errs, errors.New("ttft_ms is impossible"))
	}
	if r.MemoryMB < 0 || r.MemoryMB > 4<<20 {
		errs = append(errs, errors.New("memory_mb is impossible"))
	}
	if r.Runs < 1 || r.Runs > 1000 || r.Failures < 0 || r.Failures > 1000 {
		errs = append(errs, errors.New("runs is impossible"))
	}
	return errors.Join(errs...)
}
