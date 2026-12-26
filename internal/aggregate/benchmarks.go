package aggregate

import (
	"math"
	"sort"
	"time"

	"github.com/yeixio/toskar-ratings/internal/schema"
	"github.com/yeixio/toskar-ratings/internal/store"
)

const (
	// MinSpread is the fewest people whose speeds are shown as a range, too:
	// with fewer, the range would give away each one's speed.
	MinSpread = 5
	// outlierPeople is how many people a hardware class needs before a speed
	// far from theirs is dropped, and outlierTimes how many times faster or
	// slower than their median is too far.
	outlierPeople = 5
	outlierTimes  = 5
)

// Way is how the model was run. Speeds run in different ways are never
// combined.
type Way struct {
	PromptBand  string `json:"prompt_band"`
	Speculation string `json:"speculation"`
	Offload     string `json:"offload"`
}

// Speed is what a cohort's computers measured, run one way. Each person
// counts once, with the median of what they sent.
type Speed struct {
	Tier   string `json:"tier"`
	Cohort string `json:"cohort,omitempty"`
	Way
	People     int    `json:"people"`
	Confidence string `json:"confidence"`
	// MedianTokensPerSecond is what answers were written at. Low and High
	// are what a quarter were slower and faster than, from MinSpread people.
	MedianTokensPerSecond       float64  `json:"median_tokens_per_second"`
	LowTokensPerSecond          *float64 `json:"low_tokens_per_second,omitempty"`
	HighTokensPerSecond         *float64 `json:"high_tokens_per_second,omitempty"`
	MedianPromptTokensPerSecond *float64 `json:"median_prompt_tokens_per_second,omitempty"`
	MedianTTFTMillis            *float64 `json:"median_ttft_ms,omitempty"`
	MedianMemoryMB              *float64 `json:"median_memory_mb,omitempty"`
}

// personal is one person's speeds in one cohort, run one way.
type personal struct {
	client                    string
	tiers                     [4]string
	speed, prompt, ttft, memo float64
}

// quantile is a sorted list's value at q, between its neighbors.
func quantile(v []float64, q float64) float64 {
	at := q * float64(len(v)-1)
	low := int(math.Floor(at))
	high := min(low+1, len(v)-1)
	return v[low] + (v[high]-v[low])*(at-float64(low))
}

// medianOf is the median of the values above zero, or 0 with none.
func medianOf(values []float64) float64 {
	var v []float64
	for _, x := range values {
		if x > 0 {
			v = append(v, x)
		}
	}
	if len(v) == 0 {
		return 0
	}
	return median(v)
}

// collect turns stored benchmarks into speeds per way.
func collect(rows []store.BenchmarkRow) map[Way][]personal {
	out := map[Way][]personal{}
	for _, row := range rows {
		by := map[Way][]schema.BenchmarkResult{}
		for _, r := range row.Results {
			w := Way{PromptBand: r.PromptBand, Speculation: r.Speculation, Offload: r.Offload}
			by[w] = append(by[w], r)
		}
		for w, rs := range by {
			var speed, prompt, ttft, memo []float64
			for _, r := range rs {
				speed = append(speed, r.TokensPerSecond)
				prompt = append(prompt, r.PromptTokensPerSecond)
				ttft = append(ttft, float64(r.TTFTMillis))
				memo = append(memo, float64(r.MemoryMB))
			}
			out[w] = append(out[w], personal{client: row.Client, tiers: row.Tiers,
				speed: medianOf(speed), prompt: medianOf(prompt), ttft: medianOf(ttft), memo: medianOf(memo)})
		}
	}
	for w, list := range out {
		out[w] = dropOutliers(list)
	}
	return out
}

// onePerPerson combines what one person's computers in a cohort measured.
func onePerPerson(list []personal) []personal {
	by := map[string][]personal{}
	for _, p := range list {
		by[p.client] = append(by[p.client], p)
	}
	out := make([]personal, 0, len(by))
	for client, ps := range by {
		var speed, prompt, ttft, memo []float64
		for _, p := range ps {
			speed, prompt, ttft, memo = append(speed, p.speed), append(prompt, p.prompt), append(ttft, p.ttft), append(memo, p.memo)
		}
		out = append(out, personal{client: client, speed: medianOf(speed), prompt: medianOf(prompt), ttft: medianOf(ttft), memo: medianOf(memo)})
	}
	return out
}

func speeds(list []personal) []float64 {
	v := make([]float64, 0, len(list))
	for _, p := range list {
		v = append(v, p.speed)
	}
	return v
}

// dropOutliers leaves out speeds far from others' on the same class of
// hardware, everywhere, once there are enough to tell.
func dropOutliers(list []personal) []personal {
	class := map[string][]personal{}
	for _, p := range list {
		class[p.tiers[schema.TierClass]] = append(class[p.tiers[schema.TierClass]], p)
	}
	usual := map[string]float64{}
	for k, ps := range class {
		if people := onePerPerson(ps); len(people) >= outlierPeople {
			usual[k] = median(speeds(people))
		}
	}
	var out []personal
	for _, p := range list {
		if m := usual[p.tiers[schema.TierClass]]; m > 0 && (p.speed > m*outlierTimes || p.speed < m/outlierTimes) {
			continue
		}
		out = append(out, p)
	}
	return out
}

// summarizeSpeeds is a cohort's speeds, or false with too few people to
// share them.
func summarizeSpeeds(tier int, cohort string, w Way, list []personal) (Speed, bool) {
	people := onePerPerson(list)
	if len(people) < MinPublic {
		return Speed{}, false
	}
	v := speeds(people)
	sort.Float64s(v)
	s := Speed{Tier: schema.TierNames[tier], Cohort: cohort, Way: w, People: len(people), Confidence: confidence(len(people)),
		MedianTokensPerSecond: round(median(v), 1)}
	if len(people) >= MinSpread {
		low, high := round(quantile(v, 0.25), 1), round(quantile(v, 0.75), 1)
		s.LowTokensPerSecond, s.HighTokensPerSecond = &low, &high
	}
	// The rest are optional, so each needs enough people of its own.
	enough := func(of func(personal) float64, places int) *float64 {
		var got []float64
		for _, p := range people {
			if x := of(p); x > 0 {
				got = append(got, x)
			}
		}
		if len(got) < MinPublic {
			return nil
		}
		m := round(median(got), places)
		return &m
	}
	s.MedianPromptTokensPerSecond = enough(func(p personal) float64 { return p.prompt }, 1)
	s.MedianTTFTMillis = enough(func(p personal) float64 { return p.ttft }, 0)
	s.MedianMemoryMB = enough(func(p personal) float64 { return p.memo }, 0)
	return s, true
}

// sortSpeeds puts the narrowest tier first, then by cohort and way.
func sortSpeeds(list []Speed) {
	tier := map[string]int{}
	for i, n := range schema.TierNames {
		tier[n] = i
	}
	band := map[string]int{}
	for i, b := range schema.Contexts {
		band[b] = i
	}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i], list[j]
		switch {
		case a.Tier != b.Tier:
			return tier[a.Tier] < tier[b.Tier]
		case a.Cohort != b.Cohort:
			return a.Cohort < b.Cohort
		case a.PromptBand != b.PromptBand:
			return band[a.PromptBand] < band[b.PromptBand]
		case a.Speculation != b.Speculation:
			return a.Speculation < b.Speculation
		}
		return a.Offload < b.Offload
	})
}

// SpeedsForHardware is how fast a configuration runs at every tier for a
// client's exact cohort, narrowest first. A cohort with fewer than MinPublic
// people is left out, the exact one included. Without hardware, only
// everyone's speeds are given.
func SpeedsForHardware(rows []store.BenchmarkRow, h *schema.Hardware, backend string) []Speed {
	out := []Speed{}
	first := schema.TierGlobal
	var keys [4]string
	if h != nil {
		first, keys = schema.TierExact, schema.Cohorts(*h, backend)
	}
	for w, list := range collect(rows) {
		for tier := first; tier <= schema.TierGlobal; tier++ {
			cohort, in := "", list
			if tier < schema.TierGlobal {
				cohort, in = keys[tier], nil
				for _, p := range list {
					if p.tiers[tier] == cohort {
						in = append(in, p)
					}
				}
			}
			if s, ok := summarizeSpeeds(tier, cohort, w, in); ok {
				out = append(out, s)
			}
		}
	}
	sortSpeeds(out)
	return out
}

// ModelSpeeds are one configuration's speeds in the public snapshot.
type ModelSpeeds struct {
	Model        string  `json:"model"`
	Format       string  `json:"format"`
	Quantization string  `json:"quantization"`
	Runtime      string  `json:"runtime"`
	Backend      string  `json:"backend"`
	Speeds       []Speed `json:"speeds"`
}

// BenchmarkSnapshot is the public benchmark dataset
// (benchmarks-v1.schema.json).
type BenchmarkSnapshot struct {
	SchemaVersion int           `json:"schema_version"`
	GeneratedAt   string        `json:"generated_at"`
	MinPeople     int           `json:"min_people"`
	Models        []ModelSpeeds `json:"models"`
}

// PublicBenchmarks builds the snapshot: every configuration with its family,
// class, backend, and global cohorts, each only with MinPublic people. As
// with ratings, exact cohorts are left out.
func PublicBenchmarks(rows []store.BenchmarkRow, now time.Time) BenchmarkSnapshot {
	groups := map[store.Config][]store.BenchmarkRow{}
	for _, r := range rows {
		groups[r.Config] = append(groups[r.Config], r)
	}
	snap := BenchmarkSnapshot{SchemaVersion: schema.Version, GeneratedAt: now.UTC().Format(time.RFC3339), MinPeople: MinPublic, Models: []ModelSpeeds{}}
	for c, rs := range groups {
		m := ModelSpeeds{Model: c.Model, Format: c.Format, Quantization: c.Quantization, Runtime: c.Runtime, Backend: c.Backend}
		for w, list := range collect(rs) {
			for tier := schema.TierFamily; tier <= schema.TierGlobal; tier++ {
				by := map[string][]personal{}
				for _, p := range list {
					cohort := ""
					if tier < schema.TierGlobal {
						cohort = p.tiers[tier]
					}
					by[cohort] = append(by[cohort], p)
				}
				for cohort, in := range by {
					if s, ok := summarizeSpeeds(tier, cohort, w, in); ok {
						m.Speeds = append(m.Speeds, s)
					}
				}
			}
		}
		if len(m.Speeds) == 0 {
			continue
		}
		sortSpeeds(m.Speeds)
		snap.Models = append(snap.Models, m)
	}
	sort.Slice(snap.Models, func(i, j int) bool {
		a, b := snap.Models[i], snap.Models[j]
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		if a.Quantization != b.Quantization {
			return a.Quantization < b.Quantization
		}
		return a.Format+a.Runtime+a.Backend < b.Format+b.Runtime+b.Backend
	})
	return snap
}
