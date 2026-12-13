package eventsink

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"

	"go.uber.org/zap"
)

// dropLine is the drop accounting of one reason. pending counts the drops since the last line of the reason and
// nextLine is when the next line may be written, in unix nanoseconds. Both are atomic, so a drop that writes no line
// takes no lock; err, the error of the last batch the sink refused, is guarded by dropMu.
type dropLine struct {
	pending  atomic.Int64
	nextLine atomic.Int64
	err      error
}

func newDropLines() map[string]*dropLine {
	lines := map[string]*dropLine{}
	for _, reason := range []string{ReasonBufferFull, ReasonRetriesExhausted, ReasonPermanent, ReasonShutdown, ReasonPanic} {
		lines[reason] = &dropLine{}
	}
	return lines
}

// account counts n events dropped for reason and writes the reason's line when one is due. A line is written for the
// first drop of a reason, then at most once per interval; the drops in between are reported by the next line of the
// reason, or by a suppressed line at the end of the interval.
func (p *Pipeline) account(reason string, n int) {
	if n == 0 {
		return
	}
	d := p.drops[reason]
	d.pending.Add(int64(n))
	if p.now().UnixNano() < d.nextLine.Load() {
		return
	}
	p.writeDropLine(reason, false)
}

// noteErr records the error that made the sink refuse the batch of reason, for the line that reports it.
func (p *Pipeline) noteErr(reason string, err error) {
	p.dropMu.Lock()
	defer p.dropMu.Unlock()
	p.drops[reason].err = err
}

// flushSuppressed writes a line for every reason whose drops were suppressed, so that no drop goes unreported at the
// end of an interval or at shutdown.
func (p *Pipeline) flushSuppressed() {
	for reason, d := range p.drops {
		if d.pending.Load() > 0 {
			p.writeDropLine(reason, true)
		}
	}
}

// writeDropLine writes the line of reason with the drops pending. A line that is not trailing is skipped when another
// writer wrote one within the interval; its drops stay pending for the next line.
func (p *Pipeline) writeDropLine(reason string, trailing bool) {
	p.dropMu.Lock()
	defer p.dropMu.Unlock()
	d := p.drops[reason]
	now := p.now()
	if !trailing && now.UnixNano() < d.nextLine.Load() {
		return
	}
	n := d.pending.Swap(0)
	if n == 0 {
		return
	}
	d.nextLine.Store(now.Add(p.logEvery).UnixNano())
	fields := []zap.Field{zap.String("sink", p.sinkType), zap.String("reason", reason)}
	if d.err != nil {
		fields = append(fields, zap.String("error", safeErrorText(d.err)))
	}
	if trailing {
		p.logger.Warn("event sink dropped events, suppressed since the last line",
			append(fields, zap.Int64("suppressed", n))...)
		return
	}
	p.logger.Warn("event sink dropped events", append(fields, zap.Int64("dropped", n))...)
}

// safeErrorText is the text of err with every URL it wraps reduced to its scheme and host. A webhook URL can carry
// credentials in its userinfo and a token in its path or query; a log line must not hold them.
func safeErrorText(err error) string {
	text := err.Error()
	for cur := err; cur != nil; cur = errors.Unwrap(cur) {
		ue, ok := cur.(*url.Error)
		if !ok || ue.URL == "" {
			continue
		}
		safe := "<url>"
		if u, perr := url.Parse(ue.URL); perr == nil && u.Host != "" {
			safe = u.Scheme + "://" + u.Host
		}
		// url.Error prints the URL quoted, so both forms are replaced.
		quoted := strconv.Quote(ue.URL)
		text = strings.ReplaceAll(text, quoted[1:len(quoted)-1], safe)
		text = strings.ReplaceAll(text, ue.URL, safe)
	}
	return text
}
