package memory

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/provider"
)

func benchmarkWriter(b *testing.B, dir string) *Store {
	b.Helper()
	s, err := NewStore(dir)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := s.LockSessions(); err != nil {
		s.Close()
		b.Fatal(err)
	}
	return s
}

// Each cold iteration includes opening, locking and closing a new store on
// the same files. Warm iterations reuse the writer after one untimed lookup.
func benchmarkLookup(b *testing.B, dir string, lookup func(*testing.B, *Store)) {
	b.Run("warm", func(b *testing.B) {
		s := benchmarkWriter(b, dir)
		defer s.Close()
		lookup(b, s)
		b.ReportAllocs()
		for b.Loop() {
			lookup(b, s)
		}
	})
	b.Run("restart", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			s := benchmarkWriter(b, dir)
			lookup(b, s)
			if err := s.Close(); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkReopen(b *testing.B) {
	for _, count := range []int{1, 5, 10, 25, 50} {
		b.Run(fmt.Sprintf("sessions=%d", count), func(b *testing.B) {
			dir := b.TempDir()
			s := benchmarkWriter(b, dir)
			for range count {
				if _, err := s.NewSession("owner", "cli", "local", "owner"); err != nil {
					b.Fatal(err)
				}
			}
			// Use the store's ordering even on clocks with coarse resolution.
			sessions, err := s.List("owner", 0)
			if err != nil {
				b.Fatal(err)
			}
			if err := s.Close(); err != nil {
				b.Fatal(err)
			}
			benchmarkLookup(b, dir, func(b *testing.B, s *Store) {
				got, err := s.Open("owner", "cli", "local", "owner", 0)
				if err != nil || got.ID != sessions[0].ID {
					b.Fatal(got.ID, err)
				}
			})
			if count == 50 {
				// Isolate the cost of rooted opens, before reading any bytes.
				b.Run("openOnly", func(b *testing.B) {
					s := benchmarkWriter(b, dir)
					defer s.Close()
					var paths []string
					for _, item := range sessions {
						paths = append(paths, sessionPath(item.ID, "meta.json"))
					}
					b.ReportAllocs()
					for b.Loop() {
						for _, path := range paths {
							f, err := s.root.Open(path)
							if err != nil {
								b.Fatal(err)
							}
							f.Close()
						}
					}
				})
			}
		})
	}
}

func toolTurns(count int) []provider.Message {
	var msgs []provider.Message
	for i := 0; i < count; i += 4 {
		msgs = append(msgs, message("user", "text", fmt.Sprintf("question %d", i)),
			message("assistant", "tool_use", "lookup"), message("user", "tool_result", "result"),
			message("assistant", "text", "answer"))
	}
	return msgs
}

// A wave starts all readers together and waits for each complete turn.
// Run at a fixed iteration count to compare the same number of samples.
func BenchmarkConcurrentReopen(b *testing.B) {
	for _, n := range []int{1, 25, 50} {
		b.Run(fmt.Sprintf("users=%d", n), func(b *testing.B) {
			s := benchmarkWriter(b, b.TempDir())
			defer s.Close()
			ids, users := make([]string, n), make([]string, n)
			for i := range n {
				users[i] = fmt.Sprintf("owner%d", i)
				session, err := s.NewSession(users[i], "cli", "local", users[i])
				if err != nil {
					b.Fatal(err)
				}
				ids[i] = session.ID
				if err := s.Append(session.ID, "cli", "local", users[i], toolTurns(40)...); err != nil {
					b.Fatal(err)
				}
			}
			var elapsed, total []time.Duration
			wave := func() {
				gate := make(chan struct{})
				var ready, finished sync.WaitGroup
				ready.Add(n)
				finished.Add(n)
				opens, totals := make([]time.Duration, n), make([]time.Duration, n)
				for i := range n {
					go func() {
						defer finished.Done()
						ready.Done()
						<-gate
						start := time.Now()
						session, err := s.Open(users[i], "cli", "local", users[i], 0)
						opens[i] = time.Since(start)
						if err != nil || session.ID != ids[i] {
							b.Error("reopen", err)
							return
						}
						got, err := s.History(session.ID, 40)
						totals[i] = time.Since(start)
						if err != nil || len(got) != 40 || got[0].Text() != "question 0" {
							b.Error("history", err)
						}
					}()
				}
				ready.Wait()
				close(gate)
				finished.Wait()
				elapsed = append(elapsed, opens...)
				total = append(total, totals...)
			}
			wave()
			elapsed, total = nil, nil
			b.ResetTimer()
			for range b.N {
				wave()
			}
			b.StopTimer()
			p95 := func(values []time.Duration) float64 {
				slices.Sort(values)
				return float64(values[(95*len(values)+99)/100-1]) / float64(time.Millisecond)
			}
			b.ReportMetric(p95(elapsed), "open-p95-ms")
			b.ReportMetric(p95(total), "combined-p95-ms")
		})
	}
}

func BenchmarkRecentHistory(b *testing.B) {
	for _, count := range []int{40, 400, 2000} {
		b.Run(fmt.Sprintf("messages=%d", count), func(b *testing.B) {
			dir := b.TempDir()
			s := benchmarkWriter(b, dir)
			active, err := s.NewSession("owner", "cli", "local", "owner")
			if err != nil {
				b.Fatal(err)
			}
			msgs := toolTurns(count)
			if err := s.Append(active.ID, "cli", "local", "owner", msgs...); err != nil {
				b.Fatal(err)
			}
			if err := s.Close(); err != nil {
				b.Fatal(err)
			}
			want := msgs[count-40].Content[0].Text
			benchmarkLookup(b, dir, func(b *testing.B, s *Store) {
				got, err := s.History(active.ID, 40)
				if err != nil || len(got) != 40 || got[0].Content[0].Text != want {
					b.Fatal(len(got), err)
				}
			})
		})
	}
}
