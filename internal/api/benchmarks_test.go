package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/yeixio/toskar-ratings/internal/aggregate"
)

// bench is a benchmark of one prompt length at a speed.
func bench(client, family string, speed float64) string {
	return fmt.Sprintf(`{"schema_version":1,"client_id":%q,
	 "model":{"id":"qwen2.5-coder-7b-instruct","format":"gguf","quantization":"Q4_K_M"},
	 "runtime":{"type":"llamacpp","backend":"metal","version":"b9946"},
	 "hardware":{"platform":"macos","architecture":"arm64","vendor":"apple","family":%q,"memory_type":"unified","memory_bucket_gb":"32-64"},
	 "file_sha256":%q,"app_version":"1.19.0",
	 "results":[
	  {"workload":"coding","prompt_band":"0-8k","window_band":"8-32k","speculation":"none","offload":"all","tokens_per_second":%g,"prompt_tokens_per_second":400,"ttft_ms":200,"runs":2},
	  {"workload":"chat","prompt_band":"0-8k","window_band":"8-32k","speculation":"none","offload":"all","tokens_per_second":%g,"runs":2}]}`,
		client, family, strings.Repeat("ab", 32), speed, speed)
}

func snapshot(t *testing.T, h http.Handler) (aggregate.BenchmarkSnapshot, string) {
	t.Helper()
	rr := do(t, h, "GET", "/v1/benchmarks", "", nil, "192.0.2.20:1")
	var s aggregate.BenchmarkSnapshot
	if err := json.Unmarshal(rr.Body.Bytes(), &s); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("snapshot %d %s", rr.Code, rr.Body)
	}
	return s, rr.Body.String()
}

func post(t *testing.T, h http.Handler, body string, want int) putResponse {
	t.Helper()
	rr := do(t, h, "POST", "/v1/benchmarks", body, nil, "203.0.113.1:5000")
	if rr.Code != want {
		t.Fatalf("post %d, want %d: %s", rr.Code, want, rr.Body)
	}
	var p putResponse
	_ = json.Unmarshal(rr.Body.Bytes(), &p)
	return p
}

// Share, share again, read it for hardware like mine, see it published
// without anything about who, and take it back.
func TestBenchmarksFlow(t *testing.T) {
	_, h := server(t)
	first := post(t, h, bench(client(0), "m4-max", 10), http.StatusCreated)
	if again := post(t, h, bench(client(0), "m4-max", 40), http.StatusOK); again.Created || again.Key != first.Key {
		t.Fatalf("a second benchmark of the same setup is a new one: %+v", again)
	}
	post(t, h, bench(client(1), "m4-max", 50), http.StatusCreated)

	const mine = "/v1/models/qwen2.5-coder-7b-instruct/benchmarks?format=gguf&quantization=Q4_K_M&runtime=llamacpp&backend=metal&hardware=apple:m4-max:unified:32-64"
	speeds := func() []aggregate.Speed {
		rr := do(t, h, "GET", mine, "", nil, "192.0.2.10:1")
		var r modelBenchmarksResponse
		if err := json.Unmarshal(rr.Body.Bytes(), &r); err != nil || rr.Code != http.StatusOK || r.Speeds == nil {
			t.Fatalf("read %d %s", rr.Code, rr.Body)
		}
		return r.Speeds
	}
	// Two people are too few, even in an answer about one's own hardware.
	if got := speeds(); len(got) != 0 {
		t.Fatalf("two people's speeds were shown: %+v", got)
	}
	if s, _ := snapshot(t, h); len(s.Models) != 0 {
		t.Fatalf("two people's speeds were published: %+v", s)
	}
	post(t, h, bench(client(2), "m4-max", 60), http.StatusCreated)
	got := speeds()
	if len(got) != 5 || got[0].Tier != "exact" || got[0].People != 3 || got[0].MedianTokensPerSecond != 50 || got[0].LowTokensPerSecond != nil {
		t.Fatalf("speeds: %+v", got)
	}
	s, raw := snapshot(t, h)
	if len(s.Models) != 1 || len(s.Models[0].Speeds) != 4 {
		t.Fatalf("snapshot: %s", raw)
	}
	for _, no := range []string{"exact", "unified", "client", "abab", "b9946", "1.19.0", first.Key} {
		if strings.Contains(raw, no) {
			t.Errorf("the public snapshot says %q: %s", no, raw)
		}
	}

	// Only its sender can take a benchmark back.
	path := "/v1/benchmarks/" + first.Key
	if rr := do(t, h, "DELETE", path, "", map[string]string{"X-Ratings-Client": client(1)}, "192.0.2.10:1"); rr.Code != http.StatusForbidden {
		t.Fatalf("another client's delete: %d", rr.Code)
	}
	if rr := do(t, h, "DELETE", path, "", map[string]string{"X-Ratings-Client": client(0)}, "192.0.2.10:1"); rr.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rr.Code, rr.Body)
	}
	if got := speeds(); len(got) != 0 {
		t.Fatalf("a deleted benchmark still counts: %+v", got)
	}
}

// One person with many computers is one person.
func TestBenchmarksCountPeople(t *testing.T) {
	_, h := server(t)
	for _, family := range []string{"m1-max", "m2-max", "m3-max", "m4-max"} {
		post(t, h, bench(client(0), family, 30), http.StatusCreated)
	}
	if s, raw := snapshot(t, h); len(s.Models) != 0 {
		t.Fatalf("one person's computers were published: %s", raw)
	}
}

// A speed far from the others on the same hardware doesn't count, and the
// range appears with enough people.
func TestBenchmarksDropOutliers(t *testing.T) {
	_, h := server(t)
	for i, speed := range []float64{40, 45, 50, 55, 60, 5000} {
		post(t, h, bench(client(i), "m4-max", speed), http.StatusCreated)
	}
	s, raw := snapshot(t, h)
	for _, v := range s.Models[0].Speeds {
		if v.People != 5 || v.MedianTokensPerSecond != 50 || v.LowTokensPerSecond == nil || *v.LowTokensPerSecond != 45 || *v.HighTokensPerSecond != 55 {
			t.Fatalf("the outlier counted: %s", raw)
		}
	}
}

// Anything but the numbers and fixed words is refused.
func TestBenchmarksRefuse(t *testing.T) {
	_, h := server(t)
	good := bench(client(0), "m4-max", 40)
	for name, c := range map[string]struct {
		body string
		want int
	}{
		"a prompt":             {strings.Replace(good, `"workload":"coding"`, `"prompt":"hi","workload":"coding"`, 1), http.StatusBadRequest},
		"a person's workload":  {strings.Replace(good, `"coding"`, `"my secret plan"`, 1), http.StatusUnprocessableEntity},
		"an impossible speed":  {bench(client(0), "m4-max", 99999), http.StatusUnprocessableEntity},
		"no speed":             {bench(client(0), "m4-max", 0), http.StatusUnprocessableEntity},
		"a computer's name":    {bench(client(0), "Mike's Mac", 40), http.StatusUnprocessableEntity},
		"no results":           {good[:strings.Index(good, `"results"`)] + `"results":[]}`, http.StatusUnprocessableEntity},
		"a file's name as sum": {strings.Replace(good, strings.Repeat("ab", 32), "model.gguf", 1), http.StatusUnprocessableEntity},
	} {
		if rr := do(t, h, "POST", "/v1/benchmarks", c.body, nil, "203.0.113.1:5000"); rr.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", name, rr.Code, c.want, rr.Body)
		}
	}
}

// An admin can stop a flood of benchmarks, and floods list them.
func TestBenchmarksInvalidate(t *testing.T) {
	_, h := server(t)
	for i := range 3 {
		post(t, h, bench(client(i), "m4-max", 40), http.StatusCreated)
	}
	admin := map[string]string{"Authorization": "Bearer admin-token"}
	rr := do(t, h, "GET", "/v1/admin/batches", "", admin, "192.0.2.1:1")
	var list []struct {
		Batch      string `json:"batch"`
		Ratings    int    `json:"ratings"`
		Benchmarks int    `json:"benchmarks"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || len(list) != 1 || list[0].Benchmarks != 3 || list[0].Ratings != 0 {
		t.Fatalf("batches: %s", rr.Body)
	}
	rr = do(t, h, "POST", "/v1/admin/invalidate", `{"batch":"`+list[0].Batch+`"}`, admin, "192.0.2.1:1")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "3") {
		t.Fatalf("invalidate: %d %s", rr.Code, rr.Body)
	}
	if s, _ := snapshot(t, h); len(s.Models) != 0 {
		t.Fatal("invalidated benchmarks still count")
	}
}
