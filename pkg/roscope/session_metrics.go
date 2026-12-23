package roscope

import (
	"context"
	"sort"
	"sync"
	"time"
)

// HasLiveTelemetryInputs reports whether any configured input is a live RouterOS telemetry endpoint.
func (s *Session) HasLiveTelemetryInputs() bool {
	for _, in := range s.Config().EffectiveInputs() {
		switch in.effectiveType() {
		case InputRouterOSAPI, InputRouterOSREST:
			return true
		}
	}
	return false
}

// MetricsStore lazily initializes and returns the session's telemetry history store.
func (s *Session) MetricsStore() *MetricsStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.metricsStore == nil {
		s.metricsStore = NewMetricsStore(0)
	}
	return s.metricsStore
}

func (s *Session) telemetrySources() []RouterTelemetrySource {
	opts := s.inputOpts()
	var sources []RouterTelemetrySource
	for _, in := range s.Config().EffectiveInputs() {
		switch in.effectiveType() {
		case InputRouterOSAPI:
			sources = append(sources, newRouterOSAPITelemetry(in, opts))
		case InputRouterOSREST:
			sources = append(sources, newRouterOSRESTTelemetry(in, opts))
		}
	}
	return sources
}

// PollTelemetryOnce polls every live RouterOS input concurrently, ingests each
// sample into the session's MetricsStore, and returns enriched samples sorted
// by router and input name. It returns nil when no live inputs are configured.
func (s *Session) PollTelemetryOnce(ctx context.Context) []RouterTelemetrySample {
	if ctx.Err() != nil {
		return nil
	}
	sources := s.telemetrySources()
	if len(sources) == 0 {
		return nil
	}

	raw := make([]RouterTelemetrySample, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Add(1)
		go func(idx int, src RouterTelemetrySource) {
			defer wg.Done()
			raw[idx] = src.Poll(ctx)
		}(i, src)
	}
	wg.Wait()
	for _, src := range sources {
		_ = src.Close()
	}

	store := s.MetricsStore()
	out := make([]RouterTelemetrySample, 0, len(raw))
	for _, sample := range raw {
		out = append(out, store.Ingest(sample))
	}
	sortTelemetrySamples(out)
	return out
}

func sortTelemetrySamples(samples []RouterTelemetrySample) {
	sort.SliceStable(samples, func(i, j int) bool {
		if samples[i].Router != samples[j].Router {
			return samples[i].Router < samples[j].Router
		}
		return samples[i].InputName < samples[j].InputName
	})
}

func closedTelemetryChannel() <-chan TelemetryEvent {
	ch := make(chan TelemetryEvent)
	close(ch)
	return ch
}

// WatchTelemetry streams live router telemetry samples on a polling cadence
// until ctx is canceled. A non-positive interval falls back to the config's
// metrics_interval; when telemetry is off or no live RouterOS inputs exist it
// returns an immediately closed channel and nil error.
func (s *Session) WatchTelemetry(ctx context.Context, interval time.Duration) (<-chan TelemetryEvent, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if interval <= 0 {
		interval = s.Config().MetricsInterval()
	}
	if interval <= 0 {
		return closedTelemetryChannel(), nil
	}
	if !s.HasLiveTelemetryInputs() {
		return closedTelemetryChannel(), nil
	}
	sources := s.telemetrySources()
	if len(sources) == 0 {
		return closedTelemetryChannel(), nil
	}

	store := s.MetricsStore()
	out := make(chan TelemetryEvent, 64)
	var wg sync.WaitGroup
	for _, src := range sources {
		wg.Add(1)
		go func(src RouterTelemetrySource) {
			defer wg.Done()
			defer func() { _ = src.Close() }()

			poll := func() bool {
				sample := src.Poll(ctx)
				if ctx.Err() != nil {
					return false
				}
				enriched := store.Ingest(sample)
				select {
				case out <- TelemetryEvent{Sample: enriched}:
					return true
				case <-ctx.Done():
					return false
				}
			}

			if !poll() {
				return
			}
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if !poll() {
						return
					}
				}
			}
		}(src)
	}
	go func() {
		wg.Wait()
		close(out)
	}()
	return out, nil
}
