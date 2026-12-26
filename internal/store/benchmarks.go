package store

import (
	"context"
	"encoding/json"

	"github.com/yeixio/toskar-ratings/internal/schema"
)

// BenchmarkRow is a stored benchmark. Client is the keyed hash of who sent
// it, only so that one client counts once: it never leaves the service.
type BenchmarkRow struct {
	Config
	Client  string
	Tiers   [4]string
	Results []schema.BenchmarkResult
}

// PutBenchmark stores a benchmark, replacing the client's earlier one of the
// same configuration. It reports whether it is new. One an admin invalidated
// counts again once it is measured again, as a rating does.
func (s *Store) PutBenchmark(ctx context.Context, b schema.Benchmark, batch string) (string, bool, error) {
	key := s.setupKey("benchmark", b.ClientID, b.Model, b.Runtime, b.Hardware)
	results, err := json.Marshal(b.Results)
	if err != nil {
		return "", false, err
	}
	c := schema.Cohorts(b.Hardware, b.Runtime.Backend)
	now := s.now()
	res, err := s.db.ExecContext(ctx, `
INSERT INTO benchmarks (key, client_hash, model, format, quantization, runtime, backend, tier0, tier1, tier2, tier3, file_sha256, results, app_version, runtime_version, batch, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(key) DO NOTHING`,
		key, s.ClientHash(b.ClientID), b.Model.ID, b.Model.Format, b.Model.Quantization, b.Runtime.Type, b.Runtime.Backend,
		c[0], c[1], c[2], c[3], b.FileSHA256, string(results), b.AppVersion, b.Runtime.Version, batch, now, now)
	if err != nil {
		return "", false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return key, true, nil
	}
	_, err = s.db.ExecContext(ctx, `UPDATE benchmarks SET file_sha256 = ?, results = ?, app_version = ?, runtime_version = ?, batch = ?, invalid = 0, updated_at = ? WHERE key = ?`,
		b.FileSHA256, string(results), b.AppVersion, b.Runtime.Version, batch, now, key)
	return key, false, err
}

// DeleteBenchmark removes a client's benchmark.
func (s *Store) DeleteBenchmark(ctx context.Context, key, clientID string) error {
	if err := s.owner(ctx, "benchmarks", key, clientID); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM benchmarks WHERE key = ?`, key)
	return err
}

// BenchmarksFor returns the valid benchmarks of one configuration.
func (s *Store) BenchmarksFor(ctx context.Context, c Config) ([]BenchmarkRow, error) {
	return s.benchmarkRows(ctx, ` AND model = ? AND format = ? AND quantization = ? AND runtime = ? AND backend = ?`, c.Model, c.Format, c.Quantization, c.Runtime, c.Backend)
}

// AllBenchmarks returns every valid benchmark.
func (s *Store) AllBenchmarks(ctx context.Context) ([]BenchmarkRow, error) {
	return s.benchmarkRows(ctx, "")
}

func (s *Store) benchmarkRows(ctx context.Context, and string, args ...any) ([]BenchmarkRow, error) {

	rs, err := s.db.QueryContext(ctx, `SELECT model, format, quantization, runtime, backend, client_hash, tier0, tier1, tier2, tier3, results FROM benchmarks WHERE invalid = 0`+and, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []BenchmarkRow
	for rs.Next() {
		var r BenchmarkRow
		var results string
		if err := rs.Scan(&r.Model, &r.Format, &r.Quantization, &r.Runtime, &r.Backend, &r.Client, &r.Tiers[0], &r.Tiers[1], &r.Tiers[2], &r.Tiers[3], &results); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(results), &r.Results); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}
