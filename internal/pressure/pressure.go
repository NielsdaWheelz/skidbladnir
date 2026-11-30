// Package pressure samples host pressure, holds its level with hysteresis and
// owns the GET /v1/pressure wire: json.Marshal(Snapshot) is the response body.
package pressure

import (
	"context"
	"slices"
	"sync"
	"time"
)

// Level is the name of the sampled or held pressure level on the wire.
type Level string

// An unobserved required metric has no severity.
type severity string

const (
	unknown severity = ""
	normal  severity = "Normal"
	warm    severity = "Warm"
	hot     severity = "Hot"
)

func (s severity) above(other severity) bool {
	return other == normal && (s == warm || s == hot) || other == warm && s == hot
}

type informationalState string

const informational informationalState = "Informational"

// Phase is Recovering while the held level is above the sampled one.
type Phase string

const (
	steady     Phase = "Steady"
	recovering Phase = "Recovering"
)

// Reason names a required metric that is Warm or Hot.
type Reason string

type Snapshot struct {
	Unsupported []string `json:"unsupported"` // sorted, constant per process
	Current     Sample   `json:"current"`
	History     []Point  `json:"history"` // chronological, ends with Current
}

type Sample struct {
	SampledAt time.Time `json:"sampledAt"` // UTC
	Level     Level     `json:"level"`
	Phase     Phase     `json:"phase"`
	Reasons   []Reason  `json:"reasons"` // never nil
	Signals   Signals   `json:"signals"`
	Missing   []string  `json:"missing"` // supported but unobserved, sorted; never nil
}

type Point struct {
	SampledAt time.Time `json:"sampledAt"`
	Level     Level     `json:"level"`
}

// Field order is wire order. An unobserved signal is its zero value;
// an observed zero has a state and stays in the response.
type Signals struct {
	CPU             infoSignal               `json:"cpuPercent,omitzero"`
	Load            numericSignal            `json:"normalizedLoad,omitzero"`
	MemoryAvailable numericSignal            `json:"memoryAvailablePercent,omitzero"`
	SwapUsed        infoSignal               `json:"swapUsedPercent,omitzero"`
	DiskAvailable   numericSignal            `json:"diskAvailablePercent,omitzero"`
	CPUSome         numericSignal            `json:"cpuPsiSomeAvg60Percent,omitzero"`
	MemoryFull      numericSignal            `json:"memoryPsiFullAvg60Percent,omitzero"`
	IOFull          numericSignal            `json:"ioPsiFullAvg60Percent,omitzero"`
	MemoryPressure  signal[string, severity] `json:"memoryPressure,omitzero"`
}

type numericSignal = signal[float64, severity]
type infoSignal = signal[float64, informationalState]

type signal[T any, S severity | informationalState] struct {
	Value T `json:"value"`
	State S `json:"state"`
}

func loadSignal(load float64) numericSignal      { return classified(load, 1, 2) }
func diskSignal(available float64) numericSignal { return classified(available, 15, 5) }

func classified(value, warmAt, hotAt float64) numericSignal {
	hotter, warmer := value >= hotAt, value >= warmAt
	if hotAt < warmAt {
		hotter, warmer = value <= hotAt, value <= warmAt
	}
	switch {
	case hotter:
		return numericSignal{value, hot}
	case warmer:
		return numericSignal{value, warm}
	default:
		return numericSignal{value, normal}
	}
}

type Monitor struct {
	collector collector    // NewMonitor, then only Run's goroutine
	evaluator evaluator    // likewise
	mutex     sync.RWMutex // guards current and history
	current   Sample
	history   []Point
}

func NewMonitor() *Monitor {
	monitor := &Monitor{}
	monitor.sample(monitor.collector.collect(), time.Now())
	return monitor
}

// Run samples every five seconds, the freshness/cost trade-off: linux exposes
// these counters only as snapshots.
func (monitor *Monitor) Run(ctx context.Context) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case at := <-ticker.C:
			monitor.sample(monitor.collector.collect(), at)
		}
	}
}

func (monitor *Monitor) Snapshot() Snapshot {
	monitor.mutex.RLock()
	defer monitor.mutex.RUnlock()
	// a published Sample is never written again; the history array is, so it is copied
	return Snapshot{Unsupported: unsupported, Current: monitor.current, History: slices.Clone(monitor.history)}
}

// sample derives the host level and missing metrics, then publishes the observation.
func (monitor *Monitor) sample(signals Signals, at time.Time) {
	// Required signals appear in reason order for both platforms. CPU and swap
	// are informational. Missing names describe only this host's capabilities.
	level, reasons, missing := normal, []Reason{}, []string{}
	for _, metric := range [...]struct {
		name   string
		state  severity
		reason Reason
	}{
		{"memoryAvailablePercent", signals.MemoryAvailable.State, "Memory"},
		{"diskAvailablePercent", signals.DiskAvailable.State, "Disk"},
		{"normalizedLoad", signals.Load.State, "Load"},
		{"memoryPressure", signals.MemoryPressure.State, "Memory"},
		{"cpuPsiSomeAvg60Percent", signals.CPUSome.State, "CpuPsi"},
		{"memoryPsiFullAvg60Percent", signals.MemoryFull.State, "MemoryPsi"},
		{"ioPsiFullAvg60Percent", signals.IOFull.State, "IoPsi"},
	} {
		if slices.Contains(unsupported, metric.name) {
			continue
		}
		switch metric.state {
		case unknown:
			missing = append(missing, metric.name)
		case warm, hot:
			reasons = append(reasons, metric.reason)
			if metric.state.above(level) {
				level = metric.state
			}
		}
	}
	if len(missing) > 0 {
		level = unknown
	}
	if signals.CPU.State == "" {
		missing = append(missing, "cpuPercent")
	}
	if signals.SwapUsed.State == "" {
		missing = append(missing, "swapUsedPercent")
	}
	slices.Sort(missing)
	held, phase, heldReasons := monitor.evaluator.observe(level, reasons, at)
	current := Sample{SampledAt: at.UTC(), Level: held, Phase: phase, Reasons: heldReasons, Signals: signals, Missing: missing}

	monitor.mutex.Lock()
	defer monitor.mutex.Unlock()
	monitor.current = current
	// keep 15 minutes, at most 180 points: one per five-second sample
	cutoff := current.SampledAt.Add(-15 * time.Minute)
	first := 0
	for first < len(monitor.history) && monitor.history[first].SampledAt.Before(cutoff) {
		first++
	}
	monitor.history = append(monitor.history[first:], Point{SampledAt: current.SampledAt, Level: current.Level})
	if len(monitor.history) > 180 {
		monitor.history = monitor.history[len(monitor.history)-180:]
	}
}

// evaluator holds the reported level: it escalates at once and steps down one
// level per minute spent below the held level.
type evaluator struct {
	held          severity // unknown until the first known sample
	heldReasons   []Reason
	steppingSince time.Time // zero when no step-down is armed
}

func (state *evaluator) observe(level severity, reasons []Reason, at time.Time) (Level, Phase, []Reason) {
	if level == unknown {
		state.steppingSince = time.Time{}
		return "Unknown", steady, reasons
	}
	if state.held.above(level) {
		if state.steppingSince.IsZero() {
			state.steppingSince = at
		}
		if at.Sub(state.steppingSince) < time.Minute {
			return Level(state.held), recovering, state.heldReasons
		}
		if state.held == hot && level == normal {
			state.held, state.steppingSince = warm, time.Time{}
			return Level(warm), recovering, state.heldReasons
		}
	}
	*state = evaluator{held: level, heldReasons: reasons}
	return Level(level), steady, reasons
}
