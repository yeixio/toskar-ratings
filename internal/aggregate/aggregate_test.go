package aggregate

import (
	"encoding/json"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yeixio/toskar-ratings/internal/schema"
	"github.com/yeixio/toskar-ratings/internal/store"
)

func TestConfidence(t *testing.T) {
	for n, want := range map[int]string{1: Limited, 2: Limited, 3: Early, 9: Early, 10: Community, 500: Community} {
		if got := confidence(n); got != want {
			t.Errorf("%d ratings: %s, want %s", n, got, want)
		}
	}
}

func TestPrior(t *testing.T) {
	for _, tc := range []struct {
		mean float64
		n    int
		want float64
	}{{4.6, 0, DefaultPrior}, {4.6, 49, DefaultPrior}, {4.6, 50, 4.6}, {2.1, 900, 2.1}} {
		if got := Prior(tc.mean, tc.n); got != tc.want {
			t.Errorf("Prior(%v, %d) = %v, want %v", tc.mean, tc.n, got, tc.want)
		}
	}
}

func TestMedian(t *testing.T) {
	for _, tc := range []struct {
		in   []float64
		want float64
	}{{[]float64{7}, 7}, {[]float64{9, 1, 5}, 5}, {[]float64{4, 1}, 2.5}, {[]float64{10, 2, 8, 4}, 6}} {
		if got := median(slices.Clone(tc.in)); got != tc.want {
			t.Errorf("median(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// rating is one rating of a model on Apple hardware.
func rating(model string, stars int, family, bucket string) store.Row {
	h := schema.Hardware{Platform: "macos", Architecture: "arm64", Vendor: "apple", Family: family, MemoryType: "unified", MemoryBucket: bucket}
	return store.Row{Model: model, Format: "gguf", Quantization: "Q4_K_M", Runtime: "llama.cpp", Backend: "metal", Tiers: schema.Cohorts(h, "metal"), Stars: stars}
}

func repeat(r store.Row, n int) []store.Row { return slices.Repeat([]store.Row{r}, n) }

func TestSummarizeWeighsScores(t *testing.T) {
	five := Summarize(schema.TierGlobal, "", repeat(rating("a", 5, "m4-max", "32-64"), 1), DefaultPrior)
	if five.Average != 5 || five.WeightedScore != 3.75 { // (5 x 3.5 + 5) / 6
		t.Errorf("one 5-star rating: %+v", five)
	}
	many := Summarize(schema.TierGlobal, "", append(repeat(rating("a", 5, "m4-max", "32-64"), 40), repeat(rating("a", 4, "m4-max", "32-64"), 10)...), DefaultPrior)
	if many.Average != 4.8 || many.WeightedScore != 4.68 { // (5 x 3.5 + 240) / 55
		t.Errorf("fifty that average 4.8: %+v", many)
	}
	if five.WeightedScore >= many.WeightedScore {
		t.Error("one 5-star rating is above fifty that average 4.8")
	}
	if none := Summarize(schema.TierGlobal, "", nil, DefaultPrior); none.Ratings != 0 || none.WeightedScore != 0 {
		t.Errorf("no ratings: %+v", none)
	}
}

var day = time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)

// cohorts are a model's published cohorts, as tier and cohort.
func cohorts(t *testing.T, s Snapshot, model string) []string {
	t.Helper()
	i := slices.IndexFunc(s.Models, func(m ModelAggregate) bool { return m.Model == model })
	if i < 0 {
		return nil
	}
	var out []string
	for _, c := range s.Models[i].Cohorts {
		if c.Ratings < MinPublic {
			t.Errorf("%s %s is published with %d ratings", c.Tier, c.Cohort, c.Ratings)
		}
		out = append(out, strings.TrimSpace(c.Tier+" "+c.Cohort))
	}
	return out
}

func TestPublicNeedsThreeRatings(t *testing.T) {
	max, ultra := rating("some", 4, "m4-max", "32-64"), rating("some", 2, "m3-ultra", "128-plus")
	rows := append(repeat(max, 3), repeat(ultra, 2)...)
	rows = append(rows, repeat(rating("few", 5, "m4-max", "32-64"), 2)...)
	s := Public(rows, DefaultPrior, day)
	if len(s.Models) != 1 || s.MinRatings != 3 {
		t.Fatalf("published %+v", s)
	}
	got := cohorts(t, s, "some")
	want := []string{"family " + max.Tiers[schema.TierFamily], "class " + max.Tiers[schema.TierClass], "backend " + max.Tiers[schema.TierBackend], "global"}
	if !slices.Equal(got, want) {
		t.Errorf("cohorts %q, want %q", got, want)
	}
}

func TestPublicNeverHasExactHardware(t *testing.T) {
	row := rating("a", 4, "m4-max", "32-64")
	b, err := json.Marshal(Public(repeat(row, 50), DefaultPrior, day))
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{`"exact"`, `"` + row.Tiers[schema.TierExact] + `"`} {
		if strings.Contains(string(b), part) {
			t.Errorf("the snapshot has %s", part)
		}
	}
}

func TestPublicLanguages(t *testing.T) {
	in := func(language, family string, n int) []store.Row {
		r := rating("a", 4, family, "32-64")
		r.Language = language
		return repeat(r, n)
	}
	// Three in Spanish on two kinds of Mac: counted together.
	rows := slices.Concat(in("es", "m4-max", 2), in("es", "m2-pro", 1), in("de", "m4-max", 2), in("", "m4-max", 4))
	s := Public(rows, DefaultPrior, day)
	if len(s.Models) != 1 || len(s.Models[0].Languages) != 1 {
		t.Fatalf("published %+v", s.Models)
	}
	if l := s.Models[0].Languages[0]; l.Language != "es" || l.Ratings != 3 {
		t.Errorf("languages %+v", l)
	}
}

// What only one or two people shared about their computers isn't published,
// though enough people rated the model.
func TestPublicObservationsNeedThree(t *testing.T) {
	seen := rating("a", 4, "m4-max", "32-64")
	seen.Observations = &schema.Observations{TokensPerSecond: 61.7, TTFTMillis: 431, Starts: 9, StartFailures: 2, Crashed: true}
	speedless := rating("a", 4, "m4-max", "32-64")
	speedless.Observations = &schema.Observations{Starts: 4}
	silent := rating("a", 4, "m4-max", "32-64")

	for _, c := range Public(slices.Concat(repeat(seen, 2), repeat(silent, 8)), DefaultPrior, day).Models[0].Cohorts {
		if c.Observed != 0 || c.MedianTokensPerSecond != nil || c.MedianTTFTMillis != nil || c.SuccessfulStartRate != nil || c.CrashRate != nil || c.OutOfMemoryRate != nil {
			t.Errorf("two people's observations are published in %s: %+v", c.Tier, c)
		}
	}
	for _, c := range Public(slices.Concat(repeat(seen, 2), repeat(speedless, 1), repeat(silent, 7)), DefaultPrior, day).Models[0].Cohorts {
		if c.Observed != 3 || c.CrashRate == nil || c.SuccessfulStartRate == nil {
			t.Errorf("three people's are missing in %s: %+v", c.Tier, c)
		}
		if c.MedianTokensPerSecond != nil || c.MedianTTFTMillis != nil {
			t.Errorf("the speed of two is published in %s: %+v", c.Tier, c)
		}
	}
	if s := Global(repeat(seen, 1), DefaultPrior); s.MedianTokensPerSecond == nil || *s.MedianTokensPerSecond != 61.7 {
		t.Errorf("the service's own answer: %+v", s)
	}
}

func TestPublicOrderIsStable(t *testing.T) {
	var rows []store.Row
	for _, model := range []string{"b", "a"} {
		for _, format := range []string{"mlx", "gguf"} {
			for _, quantization := range []string{"Q8_0", "Q4_K_M"} {
				for _, family := range []string{"m4-max", "m1", "m2-pro"} {
					r := rating(model, 4, family, "32-64")
					r.Format, r.Quantization = format, quantization
					rows = append(rows, repeat(r, 3)...)
				}
			}
		}
	}
	first, _ := json.Marshal(Public(rows, DefaultPrior, day))
	for range 30 {
		rand.Shuffle(len(rows), func(i, j int) { rows[i], rows[j] = rows[j], rows[i] })
		if again, _ := json.Marshal(Public(rows, DefaultPrior, day)); string(again) != string(first) {
			t.Fatalf("another order:\n%s\n%s", first, again)
		}
	}
}
