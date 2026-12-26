package api

import (
	"net/http"
	"time"

	"github.com/yeixio/toskar-ratings/internal/aggregate"
	"github.com/yeixio/toskar-ratings/internal/schema"
)

// createBenchmark stores what a computer measured a model at, or replaces
// the client's earlier benchmark of the same configuration.
func (s *Server) createBenchmark(w http.ResponseWriter, r *http.Request) {
	var b schema.Benchmark
	if !decode(w, r, &b) || !s.clientAllowed(w, b.ClientID) {
		return
	}
	if err := b.Validate(); err != nil {
		fail(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	key, created, err := s.Store.PutBenchmark(r.Context(), b, s.batch(r))
	if err != nil {
		s.Log.Error("store benchmark", "err", err)
		fail(w, http.StatusInternalServerError, "the benchmark could not be stored")
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, putResponse{Key: key, Created: created, UpdatedAt: s.now().UTC().Format(time.RFC3339)})
}

func (s *Server) deleteBenchmark(w http.ResponseWriter, r *http.Request) {
	client := r.Header.Get("X-Ratings-Client")
	if !s.clientAllowed(w, client) {
		return
	}
	s.done(w, s.Store.DeleteBenchmark(r.Context(), r.PathValue("key"), client), http.StatusNoContent)
}

type modelBenchmarksResponse struct {
	SchemaVersion int               `json:"schema_version"`
	Model         string            `json:"model"`
	Format        string            `json:"format"`
	Quantization  string            `json:"quantization"`
	Runtime       string            `json:"runtime"`
	Backend       string            `json:"backend"`
	Speeds        []aggregate.Speed `json:"speeds"`
}

// modelBenchmarks answers "how fast is this on hardware like mine?" for one
// configuration, narrowest tier first.
func (s *Server) modelBenchmarks(w http.ResponseWriter, r *http.Request) {
	c, h, hasHardware, ok := configQuery(w, r)
	if !ok {
		return
	}
	rows, err := s.Store.BenchmarksFor(r.Context(), c)
	if err != nil {
		s.Log.Error("read benchmarks", "err", err)
		fail(w, http.StatusInternalServerError, "benchmarks could not be read")
		return
	}
	hw := &h
	if !hasHardware {
		hw = nil
	}
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, modelBenchmarksResponse{SchemaVersion: schema.Version, Model: c.Model, Format: c.Format, Quantization: c.Quantization,
		Runtime: c.Runtime, Backend: c.Backend, Speeds: aggregate.SpeedsForHardware(rows, hw, c.Backend)})
}

// benchmarks is the public snapshot of every configuration's speeds.
func (s *Server) benchmarks(w http.ResponseWriter, r *http.Request) {
	snap, err := s.BenchmarkSnapshot(r)
	if err != nil {
		s.Log.Error("aggregate benchmarks", "err", err)
		fail(w, http.StatusInternalServerError, "aggregates could not be made")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

// BenchmarkSnapshot builds the public benchmark snapshot.
func (s *Server) BenchmarkSnapshot(r *http.Request) (aggregate.BenchmarkSnapshot, error) {
	rows, err := s.Store.AllBenchmarks(r.Context())
	if err != nil {
		return aggregate.BenchmarkSnapshot{}, err
	}
	return aggregate.PublicBenchmarks(rows, s.now()), nil
}
