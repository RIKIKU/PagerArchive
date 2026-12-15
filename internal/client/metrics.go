package client

import (
	"context"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/RIKIKU/PagerArchive/internal/radio"
)

// Metrics are the client's numbers, exported over OTLP (R74). Together they
// tell a stuck radio (lines stop) from a network problem (lines and pages
// go on, sends fail and pages buffer). nil counts nothing.
type Metrics struct {
	linesRead, pagesDecoded, pagesSent, sendFailures, sendRetries, pagesDropped metric.Int64Counter

	lastDecoded, lastSent atomic.Int64 // Unix nanoseconds; 0 for never
	radio                 atomic.Int32 // 1 while rtl_fm and multimon-ng run
}

// NewMetrics registers the client's instruments on m. buf is the buffer
// whose length is reported. health is the radio's, when the client runs the
// radio pipeline (R13): then whether it's running and its health (R74a)
// are reported too. A client reading stdin passes nil and reports neither.
func NewMetrics(m metric.Meter, buf *Buffer, health *radio.Health) (*Metrics, error) {
	c := &Metrics{}
	var err error
	counter := func(name, unit, desc string) metric.Int64Counter {
		if err != nil {
			return nil
		}
		var ctr metric.Int64Counter
		ctr, err = m.Int64Counter(name, metric.WithUnit(unit), metric.WithDescription(desc))
		return ctr
	}
	c.linesRead = counter("pagerarchive.client.lines_read", "{line}", "Lines read from the decoder, pages or not.")
	c.pagesDecoded = counter("pagerarchive.client.pages_decoded", "{page}", "Lines that decoded to a page.")
	c.pagesSent = counter("pagerarchive.client.pages_sent", "{page}", "Pages the server accepted.")
	c.sendFailures = counter("pagerarchive.client.send_failures", "{attempt}", "Posts that failed: unreachable, refused or an error answer; and checks that found SERVER_URL isn't PagerArchive (R15a).")
	c.sendRetries = counter("pagerarchive.client.send_retries", "{attempt}", "Posts that were a page's second or later try.")
	c.pagesDropped = counter("pagerarchive.client.pages_dropped", "{page}", "Pages given up on, by reason: buffer_full (R15), rejected or clock_ahead.")
	if err != nil {
		return nil, err
	}
	buffered, err := m.Int64ObservableGauge("pagerarchive.client.pages_buffered", metric.WithUnit("{page}"),
		metric.WithDescription("Pages in memory waiting to be sent (R15)."))
	if err != nil {
		return nil, err
	}
	lastDecoded, err := m.Float64ObservableGauge("pagerarchive.client.last_decoded_timestamp", metric.WithUnit("s"),
		metric.WithDescription("When the last page was decoded, as a Unix time."))
	if err != nil {
		return nil, err
	}
	lastSent, err := m.Float64ObservableGauge("pagerarchive.client.last_sent_timestamp", metric.WithUnit("s"),
		metric.WithDescription("When the server last accepted a page, as a Unix time."))
	if err != nil {
		return nil, err
	}
	observed := []metric.Observable{buffered, lastDecoded, lastSent}
	var running metric.Int64ObservableGauge
	var audio, messages, restarts metric.Int64ObservableCounter
	var level, silent metric.Float64ObservableGauge
	if health != nil {
		if running, err = m.Int64ObservableGauge("pagerarchive.client.radio_running",
			metric.WithDescription("1 while rtl_fm and multimon-ng are running, 0 when they've stopped (R13).")); err != nil {
			return nil, err
		}
		// Radio health (R74a): numbers about the audio, never the audio.
		if audio, err = m.Int64ObservableCounter("pagerarchive.client.radio.audio", metric.WithUnit("By"),
			metric.WithDescription("Audio received from rtl_fm and passed to multimon-ng; 44,100 bytes a second while the dongle works.")); err != nil {
			return nil, err
		}
		if level, err = m.Float64ObservableGauge("pagerarchive.client.radio.level",
			metric.WithDescription("The audio's RMS level in dBFS since the last report (0 is full scale).")); err != nil {
			return nil, err
		}
		if silent, err = m.Float64ObservableGauge("pagerarchive.client.radio.silent", metric.WithUnit("s"),
			metric.WithDescription("Seconds since audio last came from rtl_fm (or since the client started).")); err != nil {
			return nil, err
		}
		if messages, err = m.Int64ObservableCounter("pagerarchive.client.radio.messages", metric.WithUnit("{message}"),
			metric.WithDescription("rtl_fm's messages, by kind: no_device, open_failed, usb_transfer_failed, tuner_not_locked or other.")); err != nil {
			return nil, err
		}
		if restarts, err = m.Int64ObservableCounter("pagerarchive.client.radio.restarts", metric.WithUnit("{restart}"),
			metric.WithDescription("Times the client started rtl_fm and multimon-ng again (R13b), by reason: lost_device, stalled or exited.")); err != nil {
			return nil, err
		}
		observed = append(observed, running, audio, level, silent, messages, restarts)
	}
	_, err = m.RegisterCallback(func(_ context.Context, o metric.Observer) error {
		o.ObserveInt64(buffered, int64(buf.Len()))
		if t := c.lastDecoded.Load(); t != 0 {
			o.ObserveFloat64(lastDecoded, float64(t)/1e9)
		}
		if t := c.lastSent.Load(); t != 0 {
			o.ObserveFloat64(lastSent, float64(t)/1e9)
		}
		if health != nil {
			o.ObserveInt64(running, int64(c.radio.Load()))
			o.ObserveInt64(audio, health.Bytes())
			if db, ok := health.Level(); ok {
				o.ObserveFloat64(level, db)
			}
			o.ObserveFloat64(silent, health.Silent().Seconds())
			for kind, n := range health.Messages() {
				o.ObserveInt64(messages, n, metric.WithAttributes(attribute.String("kind", kind)))
			}
			for reason, n := range health.Restarts() {
				o.ObserveInt64(restarts, n, metric.WithAttributes(attribute.String("reason", reason)))
			}
		}
		return nil
	}, observed...)
	return c, err
}

func (c *Metrics) add(ctr metric.Int64Counter, attrs ...attribute.KeyValue) {
	if c != nil {
		ctr.Add(context.Background(), 1, metric.WithAttributes(attrs...))
	}
}

func (c *Metrics) lineRead() {
	if c != nil {
		c.add(c.linesRead)
	}
}

func (c *Metrics) decoded(at time.Time) {
	if c != nil {
		c.add(c.pagesDecoded)
		c.lastDecoded.Store(at.UnixNano())
	}
}

func (c *Metrics) sent() {
	if c != nil {
		c.add(c.pagesSent)
		c.lastSent.Store(time.Now().UnixNano())
	}
}

func (c *Metrics) failed() {
	if c != nil {
		c.add(c.sendFailures)
	}
}

func (c *Metrics) retried() {
	if c != nil {
		c.add(c.sendRetries)
	}
}

func (c *Metrics) dropped(reason string) {
	if c != nil {
		c.add(c.pagesDropped, attribute.String("reason", reason))
	}
}

// Radio says whether the radio pipeline is running.
func (c *Metrics) Radio(running bool) {
	if c == nil {
		return
	}
	if running {
		c.radio.Store(1)
	} else {
		c.radio.Store(0)
	}
}
