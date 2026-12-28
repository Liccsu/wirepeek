package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Liccsu/wirepeek/internal/stream"
	"github.com/Liccsu/wirepeek/internal/transport"
)

type Stats struct {
	SpanLines    int    `json:"spanLines"`
	SpanMS       int64  `json:"spanMs"`
	RX           uint64 `json:"rx"`
	TX           uint64 `json:"tx"`
	DroppedBytes uint64 `json:"droppedBytes"`
	Evicted      uint64 `json:"evicted"`
	Lines        int    `json:"lines"`
	Memory       int    `json:"memory"`
	Suppressed   uint64 `json:"suppressed"`
}
type CaptureSummary = stream.CaptureSummary

type CaptureIndex struct {
	Captures     []CaptureSummary `json:"captures"`
	LastID       uint64           `json:"lastId"`
	Cursor       Cursor           `json:"cursor"`
	Suppressed   uint64           `json:"suppressed"`
	DroppedBytes uint64           `json:"droppedBytes"`
}

// ClearBoundary identifies the first frame after a successful buffer reset
// and the last line that preceded it. Highlights also change Epoch.
type ClearBoundary struct {
	Version uint64 `json:"version"`
	Through uint64 `json:"through"`
}

type Frame struct {
	Cleared     ClearBoundary    `json:"cleared"`
	LastID      uint64           `json:"lastId"` // Monotonic even when paused updates omit the tail.
	Version     uint64           `json:"version"`
	Epoch       uint64           `json:"epoch"`
	FirstID     uint64           `json:"firstId"`
	Delta       bool             `json:"delta"`
	Lines       []stream.Line    `json:"lines"`
	Partial     string           `json:"partial"`
	PartialHex  string           `json:"partialHex"`
	PartialRule string           `json:"partialRule,omitempty"`
	Stats       Stats            `json:"stats"`
	Captures    []CaptureSummary `json:"captures"`
	highlights  []*regexp.Regexp
}
type View struct {
	Frame             *Frame           `json:"frame"`
	Status            transport.Status `json:"status"`
	Recording         Recording        `json:"recording"`
	RecordingID       uint64           `json:"recordingId"`
	RecordingFinished bool             `json:"recordingFinished"`
}
type packet struct {
	timed    bool
	resets   *atomic.Uint64
	data     []byte
	replay   segment
	received time.Time
	gap      uint64
	reset    uint64
	boundary string
	meta     map[string]string
	command  func(*worker)
	query    bool
	ack      chan struct{}
}
type worker struct {
	resets              *atomic.Uint64
	changed             chan struct{} // Shared, one-shot wakeup for log waiters.
	linkEnd             string
	ring                *stream.Ring
	framer              stream.Framer
	detector            *stream.Detector
	seq, version, epoch uint64
	cleared             ClearBoundary
	generation          uint64
	nextGap             uint64
	reset               uint64
	nextSession         string
	received            time.Time
	previousLine        time.Time
	// One timestamp per possible retained ID. No scanning or allocations on receive.
	readTimes  [logCapacity]time.Time
	contiguous int
	ordered    int // Length of the timed, wall-clock ordered suffix across sessions.
	stamp      string
	meta       map[string]string
	highlights []*regexp.Regexp
}

const logCapacity = 10000

func newLogRing() *stream.Ring { return stream.NewRing(logCapacity, 16<<20) }

// Measure the latest uninterrupted suffix, clipped to both ring limits.
// Subtract endpoints once to avoid accumulating per-line rounding errors.
func (w *worker) bufferSpan() (int, int64) {
	n := min(w.contiguous, w.ring.Len())
	if n < 2 {
		return n, 0
	}
	first := w.readTimes[(w.seq-uint64(n)+1)%logCapacity]
	last := w.readTimes[w.seq%logCapacity]
	return n, last.Sub(first).Milliseconds()
}

func (w *worker) clearBuffer() {
	w.cleared = ClearBoundary{Version: w.version + 1, Through: w.seq}
	w.linkEnd = ""
	w.ring = newLogRing()
	w.ordered = 0
	w.contiguous = 0
	w.previousLine = time.Time{}
	w.framer = stream.Framer{Codec: w.framer.Codec}
	w.nextGap, w.nextSession = 0, ""
	w.generation++
	w.epoch++
}

func (w *worker) line(b []byte, continued bool) stream.Line {
	w.seq++
	if w.stamp == "" && !w.received.IsZero() {
		w.stamp = w.received.Format("15:04:05.000")
	}
	l := w.framer.Codec.MakeLineAt(w.seq, b, continued, w.stamp)
	l.Gap, l.Session = w.nextGap, w.nextSession
	// Use the read completing each line, never the formatted wall clock.
	// Fit the interval in existing header padding. Omit overlong spans.
	if l.Gap == 0 && l.Session == "" && !w.previousLine.IsZero() && !w.received.IsZero() && !w.received.Before(w.previousLine) {
		if ms := w.received.Sub(w.previousLine).Milliseconds(); ms <= int64(^uint32(0)) {
			l.HasDelta, l.DeltaMS = true, uint32(ms)
		}
	}
	if !l.HasDelta {
		w.contiguous = 0
	}
	if w.received.IsZero() {
		w.ordered = 0
	} else {
		// Binary search on demand needs wall time, even across reconnects.
		// Go's monotonic comparison alone can hide a wall-clock correction.
		if w.ordered > 0 && w.received.Round(0).Before(w.readTimes[(w.seq-1)%logCapacity].Round(0)) {
			w.ordered = 0
		}
		w.ordered = min(w.ordered+1, logCapacity)
		w.readTimes[w.seq%logCapacity] = w.received
		w.contiguous = min(w.contiguous+1, logCapacity)
	}
	w.previousLine = w.received
	w.nextGap, w.nextSession = 0, ""
	return l
}

type Engine struct {
	timed           bool
	readPending     atomic.Bool
	gapPending      atomic.Uint64
	input           chan packet
	done            chan struct{}
	frame           atomic.Pointer[Frame]
	status          atomic.Pointer[transport.Status]
	configured      atomic.Pointer[transport.Config]
	jlinkRetry      atomic.Pointer[jlinkRetryPermission]
	record          atomic.Pointer[recorder]
	lastSessionID   uint64 // protected by control
	lastRecordingID uint64 // protected by control
	retiring        sync.WaitGroup
	rx, tx, dropped atomic.Uint64
	control         sync.Mutex
	cancel          context.CancelFunc
	sessionDone     chan struct{}
	lastLinkID      atomic.Uint64
	linkMu          sync.Mutex
	link            *connection
	writeMu         sync.Mutex
	open            transport.OpenFunc
	closed          bool
	searching       atomic.Bool
}
type connection struct {
	id uint64
	transport.Link
	config   transport.Config // protected by linkMu once published
	once     sync.Once
	closeErr error
	failure  atomic.Pointer[string]
}

func (c *connection) Close() error {
	c.once.Do(func() {
		if backend, ok := c.Link.(interface{ CloseAfterWriteFailure() error }); ok && c.failure.Load() != nil {
			c.closeErr = backend.CloseAfterWriteFailure()
		} else {
			c.closeErr = c.Link.Close()
		}
	})
	return c.closeErr
}

func New() *Engine                                { return NewWithOpen(transport.Open) }
func NewWithOpen(open transport.OpenFunc) *Engine { return newEngine(open, false) }

// NewTimed opts into bounded two-second pre-trigger and one-second
// post-trigger windows by default for live links.
func NewTimed() *Engine { return newEngine(transport.Open, true) }

func newEngine(open transport.OpenFunc, timed bool) *Engine {
	e := &Engine{timed: timed, input: make(chan packet, 256), done: make(chan struct{}), open: open}
	e.status.Store(&transport.Status{SourceID: 1, State: "DISCONNECTED"})
	e.frame.Store(&Frame{Lines: []stream.Line{}, Captures: []CaptureSummary{}})
	go e.process()
	return e
}
func (e *Engine) setStatus(s transport.Status) {
	e.updateStatus(s, 0)
}

// Transport callbacks can outlive their opener. Check on each CAS attempt
// so a late listener close cannot clear the next session's stop target.
func (e *Engine) updateStatus(s transport.Status, expected uint64) bool {
	for {
		prev := e.status.Load()
		if expected != 0 && prev.SessionID != expected {
			return false
		}
		next := s
		if (next.State == "LISTENING" || next.State == "CONNECTING") && next.Error == "" {
			next.Error = prev.Error
		}
		if next.State == "" {
			next = *prev
			next.Target = s.Target
		} else if next.State == "CONNECTED" && next.Target == "" {
			next.Target = prev.Target
		}
		if len(next.Target) > 8192 {
			next.Target = next.Target[len(next.Target)-8192:]
		}
		now := time.Now()
		// Preserve the handoff through retries and a quick disconnect until
		// the next manual open or file import starts a different session.
		if prev.ReleasedAtMS != 0 && next.Source == "" {
			next.ReleasedAtMS = prev.ReleasedAtMS
			next.ResumedAtMS = prev.ResumedAtMS
			next.FirstRXAtMS = prev.FirstRXAtMS
			if next.State == "CONNECTED" && next.ResumedAtMS == 0 {
				next.ResumedAtMS = now.UnixMilli()
			}
		}
		// Automatic retries and new peers of one listener belong to the
		// same manual open. File imports supply their own session ID.
		if next.State == "DISCONNECTED" && next.RetryAt == 0 {
			next.SessionID = 0
		} else if expected != 0 || next.SessionID == 0 {
			next.SessionID = prev.SessionID
		}
		// Publish the source and status together. Neither wall time nor the
		// pair of zero IDs distinguishes successive completed imports.
		next.LocalSession = next.SessionID != 0 && next.SessionID == prev.SessionID && prev.LocalSession
		next.SourceID = prev.SourceID
		if next.SessionID != prev.SessionID || next.ConnectionID != prev.ConnectionID || next.State != prev.State {
			next.SourceID++
		}
		next.At = now.Format(time.RFC3339Nano)
		if e.status.CompareAndSwap(prev, &next) {
			return true
		}
	}
}
func (e *Engine) Connect(c transport.Config) error {
	return e.Open(c, true)
}

// Open leaves an existing link, listener, import or retry untouched unless
// replacement was explicitly requested.
func (e *Engine) Open(c transport.Config, replace bool) error {
	return e.openSession(c, replace, false)
}

// OpenDesktop identifies the form that already holds this configuration.
// Publish the origin with the session, before any asynchronous notification.
func (e *Engine) OpenDesktop(c transport.Config) error {
	return e.openSession(c, false, true)
}

func (e *Engine) openSession(c transport.Config, replace, local bool) error {
	c.RTT.AllowConnectRetries = false
	c.RTT.JLinkRetryLibrary = ""
	if err := c.Validate(); err != nil {
		return err
	}
	e.control.Lock()
	defer e.control.Unlock()
	if e.closed {
		return fmt.Errorf("engine closed")
	}
	if s := e.status.Load(); !replace && (s.State != "DISCONNECTED" || s.RetryAt != 0) {
		return fmt.Errorf("LINK_BUSY: %s %s", s.State, s.Endpoint)
	}
	if local && c.Kind == "rtt" && c.RTT.Backend == transport.RTTBackendNative {
		if p := e.jlinkRetry.Load(); p != nil && c == p.config {
			c.RTT.AllowConnectRetries = true
			c.RTT.JLinkRetryLibrary = p.library
		}
	}
	return e.startLocked(c, 0, local)
}

type jlinkRetryPermission struct {
	config  transport.Config
	library string
}

// ConfirmJLinkRetry binds a one-shot exception to the exact failed
// desktop request. An intervening open invalidates the displayed warning.
func (e *Engine) ConfirmJLinkRetry(c transport.Config, at string) error {
	return e.acceptJLinkRetry(c, at, false)
}

func (e *Engine) RememberJLinkRetry(c transport.Config, at string) error {
	return e.acceptJLinkRetry(c, at, true)
}

func (e *Engine) acceptJLinkRetry(c transport.Config, at string, remember bool) error {
	e.control.Lock()
	defer e.control.Unlock()
	s, prior := e.status.Load(), e.configured.Load()
	if e.closed || !s.JLinkRetryConfirmation || s.At != at || s.State != "DISCONNECTED" || s.RetryAt != 0 ||
		prior == nil || c != *prior || c.Kind != "rtt" || c.RTT.Backend != transport.RTTBackendNative {
		return errors.New("连接状态或参数已变化，请核对后重新连接")
	}
	if remember && s.JLinkRetryLibrary == "" {
		return errors.New("无法核对 J-Link 通信库，不能记住重试授权")
	}
	c.RTT.AllowConnectRetries = true
	c.RTT.JLinkRetryLibrary = s.JLinkRetryLibrary
	if err := e.startLocked(c, 0, true); err != nil {
		return err
	}
	if remember {
		e.jlinkRetry.Store(&jlinkRetryPermission{config: *prior, library: s.JLinkRetryLibrary})
	}
	return nil
}

// Revocation affects future manual opens and does not stop the current session.
func (e *Engine) ForgetJLinkRetry() {
	e.control.Lock()
	defer e.control.Unlock()
	e.jlinkRetry.Store(nil)
}

// The automatic reconnect stopped without permission. A remembered local
// target can use the normal Connect button. Revocation restores the prompt.
func (e *Engine) DesktopJLinkRetry(s *transport.Status) bool {
	p := e.jlinkRetry.Load()
	if p == nil {
		return false
	}
	if s.JLinkRetryConfirmation && s.JLinkRetryLibrary == p.library {
		if cfg := e.configured.Load(); cfg != nil && *cfg == p.config {
			s.JLinkRetryManual = true
			s.JLinkRetryConfirmation = false
		}
	}
	return true
}

// ResumeSerial requires a specific successful release and the same USB
// identity. The transport rechecks that identity before touching the driver.
func (e *Engine) ResumeSerial(c transport.Config, at string) error {
	if err := c.Validate(); err != nil {
		return err
	}
	e.control.Lock()
	defer e.control.Unlock()
	s, prior := e.status.Load(), e.configured.Load()
	if e.closed || !s.CanResume || s.At != at || s.State != "DISCONNECTED" || s.RetryAt != 0 || prior == nil ||
		c.Kind != "serial" || c.SerialBinding == "" || prior.SerialBinding != c.SerialBinding {
		return transport.ErrSerialIdentity
	}
	return e.startLocked(c, s.ReleasedAtMS, true)
}

func (e *Engine) nextSessionLocked() (uint64, error) {
	if e.lastSessionID >= 1<<53-1 {
		return 0, errors.New("会话编号已用尽")
	}
	e.lastSessionID++
	return e.lastSessionID, nil
}

func (e *Engine) startLocked(c transport.Config, releasedAt int64, local bool) error {
	id, err := e.nextSessionLocked()
	if err != nil {
		return err
	}
	e.stop()
	saved := c
	saved.RTT.AllowConnectRetries = false
	saved.RTT.JLinkRetryLibrary = ""
	e.configured.Store(&saved)
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.sessionDone = make(chan struct{})
	// A manual connect starts a new session: drop the previous link's error
	// instead of carrying it into the status bar.
	e.status.Store(&transport.Status{SourceID: e.status.Load().SourceID + 1, SessionID: id, LocalSession: local, State: "CONNECTING", ReleasedAtMS: releasedAt, Endpoint: c.Metadata()["endpoint"], At: time.Now().Format(time.RFC3339Nano)})
	go e.session(ctx, c, id, e.sessionDone)
	return nil
}

// ConfigurationForPoll keeps an intervening manual open from pairing a new
// configuration with the old status. During automatic retries the connection
// can change within one session. Idle states retain the source ID even
// when the session and connection IDs have both returned to zero.
func (e *Engine) ConfigurationForPoll(sessionID, connectionID, sourceID uint64) *transport.Config {
	e.control.Lock()
	defer e.control.Unlock()
	e.linkMu.Lock()
	defer e.linkMu.Unlock()
	s := e.status.Load()
	if s.SessionID != sessionID || s.ConnectionID != connectionID || s.SourceID != sourceID {
		return nil
	}
	c, _ := e.Configuration()
	return &c
}

// Configuration returns the last requested link, even after a failed dial.
// Poll reports the actual state independently.
func (e *Engine) Configuration() (transport.Config, bool) {
	c := e.configured.Load()
	if c == nil {
		return transport.Config{}, false
	}
	return *c, true
}

func (e *Engine) Disconnect() {
	e.control.Lock()
	defer e.control.Unlock()
	e.disconnectLocked()
}

// DisconnectSession applies a desktop stop only to the displayed open or
// import. Check and stop under the same lock as manual replacement.
func (e *Engine) DisconnectSession(id uint64) error {
	e.control.Lock()
	defer e.control.Unlock()
	if e.closed || id == 0 || e.status.Load().SessionID != id {
		return errors.New("会话已变化，请重新核对当前操作")
	}
	e.disconnectLocked()
	return nil
}

func (e *Engine) disconnectLocked() {
	e.stop()
	if !e.closed {
		// Publish the final fragment and any truncated capture before returning.
		e.dispatchLocked(func(*worker) {}, true)
	}
}

// ReleaseSerial stops only the serial session shown when the user clicked.
// Hold control until the handle is closed and the final RX boundary published.
func (e *Engine) ReleaseSerial(port, at string) error {
	// SendMarked and SetSignals may acquire control while holding writeMu.
	if !e.writeMu.TryLock() {
		return errors.New("TX_BUSY: 请等待发送或信号设置完成再让出串口")
	}
	defer e.writeMu.Unlock()
	e.control.Lock()
	defer e.control.Unlock()
	s, c := e.status.Load(), e.configured.Load()
	if e.closed || c == nil || c.Kind != "serial" || c.Port != port || s.Endpoint != port ||
		s.At != at || s.Source != "" || (s.State != "CONNECTED" && s.State != "CONNECTING" && s.RetryAt == 0) {
		return errors.New("串口状态已变化，请核对当前连接")
	}
	e.stop()
	releasedAt := time.Now().UnixMilli()
	e.dispatchLocked(func(*worker) {}, true)
	if result := e.status.Load(); result.Error != "" {
		return fmt.Errorf("未能确认串口释放：%s", result.Error)
	}
	if c.SerialBinding != "" {
		released := *e.status.Load()
		released.CanResume = true
		released.ReleasedAtMS = releasedAt
		released.ResumedAtMS = 0
		released.FirstRXAtMS = 0
		e.status.Store(&released)
	}
	return nil
}

func (e *Engine) stop() {
	if e.cancel != nil {
		e.cancel()
		<-e.sessionDone
		e.cancel = nil
	}
}
func (e *Engine) Close() {
	e.control.Lock()
	defer e.control.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	e.jlinkRetry.Store(nil)
	e.stop()
	if r := e.record.Load(); r != nil {
		r.close()
	}
	// A recorder swapped out by a concurrent start can still be writing
	// buffered RAW data and its index. No new swaps are possible once closed.
	e.retiring.Wait()
	close(e.input)
	<-e.done
}
func (e *Engine) session(ctx context.Context, c transport.Config, sessionID uint64, done chan struct{}) {
	defer close(done)
	timed := e.timed || c.TimedCapture
	endpoint := c.Metadata()["endpoint"]
	for {
		var resets atomic.Uint64
		rtt := c.Kind == "rtt"
		report := func(s transport.Status) {
			if !e.updateStatus(s, sessionID) || !rtt || !s.TargetReset {
				return
			}
			// Preserve ordering with already queued bytes. If the queue
			// is full, the next accepted read carries the same generation.
			id := resets.Add(1)
			select {
			case e.input <- packet{reset: id}:
			default:
			}
		}
		raw, err := e.open(ctx, c, report)
		c.RTT.AllowConnectRetries = false // Do not pass consent to a reconnect or a live link.
		c.RTT.JLinkRetryLibrary = ""
		var link *connection
		var gap uint64
		var ended time.Time
		endSession := func(reason string) {
			e.input <- packet{boundary: reason, gap: gap, received: ended}
			if timed {
				e.readPending.Store(false)
			}
		}
		if raw != nil {
			link = &connection{Link: raw, config: c}
		}
		if err == nil && ctx.Err() == nil {
			e.linkMu.Lock()
			link.id = e.lastLinkID.Add(1)
			e.link = link
			e.linkMu.Unlock()
			meta := c.Metadata()
			if peer, ok := raw.(interface{ RemoteAddr() net.Addr }); ok {
				meta["peer"] = peer.RemoteAddr().String()
			}
			e.input <- packet{boundary: "new connection", meta: meta, reset: resets.Load(), resets: &resets, timed: timed}
			if timed {
				e.gapPending.Store(0)
			}
			e.setStatus(transport.Status{State: "CONNECTED", ConnectionID: link.id, Endpoint: endpoint, Peer: meta["peer"]})
			gap, ended, err = e.read(ctx, link, &resets, timed)
			if failure := link.failure.Load(); failure != nil {
				err = errors.Join(err, errors.New(*failure))
			}
			e.linkMu.Lock()
			c = link.config
			e.link = nil
			e.linkMu.Unlock()
		} else if link != nil {
			err = errors.Join(err, link.Close())
		}
		var closeErr error
		if link != nil {
			closeErr = link.closeErr
		}
		// A failed setup may have acquired a handle without returning a link.
		if c.Kind == "serial" && errors.Is(err, transport.ErrSerialCleanup) {
			closeErr = err
		}
		if closeErr == net.ErrClosed || (c.Kind != "serial" && errors.Is(closeErr, net.ErrClosed)) {
			closeErr = nil
		}
		if ctx.Err() != nil {
			closeMessage := transport.Describe(closeErr)
			e.setStatus(transport.Status{State: "DISCONNECTED", Endpoint: endpoint, Error: closeMessage})
			endSession("manual disconnect")
			return
		}
		// A clean client FIN ends one session, not the server. Queue the
		// boundary before accepting more bytes and keep the listener busy
		// to other Open calls. Joined write/close failures still back off.
		if c.Kind == "tcp-server" && link != nil && err == io.EOF {
			e.setStatus(transport.Status{State: "CONNECTING", Endpoint: endpoint})
			endSession("EOF")
			continue
		}
		message := transport.Describe(err)
		retry := c.Reconnect || (c.Kind == "tcp-server" && link != nil)
		if c.Kind == "serial" && (errors.Is(err, transport.ErrSerialIdentity) ||
			errors.Is(err, transport.ErrSerialCapacity) || errors.Is(err, transport.ErrSerialOwned)) {
			retry = false
		}
		// A serial driver that failed to close may still own the port.
		// Reopening could also toggle DTR/RTS during a firmware update.
		if c.Kind == "serial" && closeErr != nil {
			retry = false
			message = "串口关闭失败，已停止重连：" + message
		}
		status := transport.Status{State: "DISCONNECTED", Endpoint: endpoint, Error: message}
		if rtt && c.RTT.Backend == transport.RTTBackendNative && errors.Is(err, transport.ErrJLinkRetryConfirmation) {
			retry = false
			status.JLinkRetryConfirmation = e.status.Load().LocalSession
			if warning, ok := errors.AsType[*transport.JLinkRetryWarning](err); ok && status.JLinkRetryConfirmation {
				status.JLinkRetryLibrary = warning.Library
			}
		}
		delay := time.Duration(c.ReconnectMS) * time.Millisecond
		if retry {
			status.RetryAt = time.Now().Add(delay).UnixMilli()
		} else if c.Kind == "serial" && closeErr == nil {
			// A rejected or unavailable adapter has not ended the original
			// offline interval. Only another explicit action can try again.
			prev := e.status.Load()
			status.CanResume = prev.ReleasedAtMS != 0 && prev.ResumedAtMS == 0
		}
		e.setStatus(status)
		endSession(message)
		if !retry {
			return
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			e.setStatus(transport.Status{State: "DISCONNECTED", Endpoint: endpoint})
			return
		case <-timer.C:
		}
		// Keep the last failure visible while attempting a reconnect.
		e.setStatus(transport.Status{State: "CONNECTING", Endpoint: endpoint, Error: message})
	}
}

// LiveReconnect reads the policy only for the connection in this poll.
func (e *Engine) LiveReconnect(id uint64) *bool {
	if id == 0 {
		return nil
	}
	e.linkMu.Lock()
	defer e.linkMu.Unlock()
	if e.link == nil || e.link.id != id || e.link.failure.Load() != nil {
		return nil
	}
	enabled := e.link.config.Reconnect
	return &enabled
}

func (e *Engine) SetReconnect(enabled bool) error {
	return e.setReconnect(0, enabled)
}

func (e *Engine) SetLinkReconnect(id uint64, enabled bool) error {
	if id == 0 {
		return errors.New("请先确认当前连接")
	}
	return e.setReconnect(id, enabled)
}

func (e *Engine) setReconnect(id uint64, enabled bool) error {
	e.linkMu.Lock()
	defer e.linkMu.Unlock()
	if e.link == nil {
		return fmt.Errorf("DISCONNECTED: 连接已断开")
	}
	if id != 0 && (e.link.id != id || e.status.Load().ConnectionID != id || e.link.failure.Load() != nil) {
		return errors.New("连接已变化，请重新核对断线重连设置")
	}
	if e.link.config.Kind == "tcp-server" {
		return fmt.Errorf("TCP 服务端在客户端退出后自动重新监听")
	}
	e.link.config.Reconnect = enabled
	updated := e.link.config
	e.configured.Store(&updated)
	return nil
}

func (e *Engine) read(ctx context.Context, link transport.Link, resets *atomic.Uint64, timed bool) (uint64, time.Time, error) {
	stop := make(chan struct{})
	closed := make(chan error, 1)
	go func() {
		select {
		case <-ctx.Done():
		case <-stop:
		}
		closed <- link.Close()
	}()
	buf := make([]byte, 32768)
	var lost, lastReset uint64
	start := newConnection
	opened := e.status.Load()
	waitFirst := opened.ResumedAtMS != 0 && opened.FirstRXAtMS == 0
	for {
		n, err := link.Read(buf)
		// Guard both data and EOF until queued, including a slow Close.
		if timed {
			e.readPending.Store(true)
		}
		received := time.Now()
		if n > 0 {
			b := append([]byte(nil), buf[:n]...)
			e.rx.Add(uint64(n))
			reset := resets.Load()
			if start == 0 && lastReset != reset {
				start = targetReset
			}
			if r := e.record.Load(); r != nil {
				r.offer(b, start)
			}
			start, lastReset = 0, reset
			select {
			case e.input <- packet{data: b, received: received, gap: lost, reset: reset}:
				lost = 0
				// Timestamp the first accepted chunk, even without a newline.
				// A dropped chunk never becomes visible. Keep At stable for release.
				if waitFirst {
					first := *opened
					first.FirstRXAtMS = received.UnixMilli()
					e.status.CompareAndSwap(opened, &first)
					waitFirst = false
				}
			default:
				e.dropped.Add(uint64(n))
				lost += uint64(n)
			}
			if timed {
				e.gapPending.Store(lost)
			}
		}
		if err != nil || ctx.Err() != nil {
			close(stop)
			closeErr := <-closed
			if closeErr == nil || closeErr == net.ErrClosed {
				return lost, received, err
			}
			return lost, received, errors.Join(err, closeErr)
		}
		if timed {
			e.readPending.Store(false)
		}
	}
}
func (e *Engine) Send(text, mode, ending string) error {
	return e.send(context.Background(), text, mode, ending, nil, nil)
}

func (e *Engine) SendCRC(text, mode, ending string, crc stream.CRC16Modbus) error {
	return e.send(context.Background(), text, mode, ending, &crc, nil)
}

// SendOnConnection binds a desktop command to the connection shown at submit time.
func (e *Engine) SendOnConnection(id uint64, text, mode, ending string, crc *stream.CRC16Modbus) error {
	if id == 0 {
		return fmt.Errorf("请选择已连接的设备")
	}
	return e.sendGuarded(context.Background(), text, mode, ending, crc, nil, &exchangeGuard{id: id})
}

func (e *Engine) send(ctx context.Context, text, mode, ending string, crc *stream.CRC16Modbus, receipt *Receipt) error {
	return e.sendGuarded(ctx, text, mode, ending, crc, receipt, nil)
}

func (e *Engine) sendGuarded(ctx context.Context, text, mode, ending string, crc *stream.CRC16Modbus, receipt *Receipt, guard *exchangeGuard) error {
	if !e.writeMu.TryLock() {
		return fmt.Errorf("TX_BUSY: write or exchange in progress")
	}
	defer e.writeMu.Unlock()
	return e.sendLocked(ctx, text, mode, ending, crc, receipt, guard)
}

func (e *Engine) sendLocked(ctx context.Context, text, mode, ending string, crc *stream.CRC16Modbus, receipt *Receipt, guard *exchangeGuard) error {
	b, err := stream.EncodeWithCRC(text, mode, ending, crc)
	if err != nil {
		return err
	}
	e.linkMu.Lock()
	link := e.link
	e.linkMu.Unlock()
	if link == nil {
		return fmt.Errorf("DISCONNECTED: connect before sending")
	}
	if guard != nil && link.id != guard.id {
		return fmt.Errorf("连接已变化，请重新预览")
	}
	if receipt != nil {
		if guard != nil {
			guard.before, err = e.CaptureIndex()
			receipt.Cursor = guard.before.Cursor
		} else {
			receipt.Cursor, err = e.Mark()
		}
		if err != nil {
			return err
		}
	}
	total := len(b)
	for len(b) > 0 {
		if err := ctx.Err(); err != nil {
			if len(b) == total {
				return err
			}
			// Never append another request to an abandoned partial frame.
			failure := fmt.Errorf("send: partial frame: %w", err)
			message := failure.Error()
			link.failure.Store(&message)
			return errors.Join(failure, link.Close())
		}
		n, err := link.Write(b)
		e.tx.Add(uint64(n))
		if receipt != nil {
			receipt.Bytes += n
		}
		b = b[n:]
		if err != nil {
			message := "send: " + transport.Describe(err)
			link.failure.Store(&message)
			return errors.Join(errors.New(message), link.Close())
		}
		if n == 0 {
			message := io.ErrShortWrite.Error()
			link.failure.Store(&message)
			return errors.Join(io.ErrShortWrite, link.Close())
		}
	}
	return nil
}
func (e *Engine) SetSignals(dtr, rts bool) error {
	return e.setSignals(0, dtr, rts)
}

// SetSignalsOnConnection requires the serial connection shown by the desktop.
func (e *Engine) SetSignalsOnConnection(id uint64, dtr, rts bool) error {
	if id == 0 {
		return fmt.Errorf("请选择已连接的串口")
	}
	return e.setSignals(id, dtr, rts)
}

func (e *Engine) setSignals(id uint64, dtr, rts bool) error {
	if !e.writeMu.TryLock() {
		return fmt.Errorf("TX_BUSY")
	}
	defer e.writeMu.Unlock()
	e.linkMu.Lock()
	link := e.link
	e.linkMu.Unlock()
	if link == nil {
		return fmt.Errorf("connect a serial port first")
	}
	if id != 0 && link.id != id {
		return fmt.Errorf("串口连接已变化，请重新核对 DTR / RTS")
	}
	p, ok := link.Link.(interface {
		SetDTR(bool) error
		SetRTS(bool) error
	})
	if !ok {
		return fmt.Errorf("connect a serial port first")
	}
	if err := p.SetDTR(dtr); err != nil {
		return fmt.Errorf("DTR: %s", transport.Describe(err))
	}
	var signalErr error
	if err := p.SetRTS(rts); err != nil {
		signalErr = fmt.Errorf("DTR 已更新，RTS: %s", transport.Describe(err))
	}
	e.linkMu.Lock()
	link.config.DTR = dtr
	if signalErr == nil {
		link.config.RTS = rts
	}
	applied := link.config
	if e.link == link {
		e.configured.Store(&applied)
	}
	e.linkMu.Unlock()
	metaErr := e.command(func(w *worker) {
		e.linkMu.Lock()
		current := e.link == link
		e.linkMu.Unlock()
		if current {
			w.meta = applied.Metadata()
		}
	})
	return errors.Join(signalErr, metaErr)
}
func (e *Engine) Poll(version uint64) View {
	return e.Update(version, 0, 0, false)
}

// Snapshot returns the current immutable frame without UI decoration.
// The slices must only be read. Use SearchLogs for owned line headers.
func (e *Engine) Snapshot() Frame { return *e.frame.Load() }

// Update runs on the caller goroutine. A slow WebView may skip any number of
// frames. Send the tail from scratch only when its cursor has fallen off.
func (e *Engine) Update(version, cursor, epoch uint64, paused bool) View {
	f := e.frame.Load()
	v := View{Status: *e.status.Load()}
	if version == 0 || f.Version != version {
		frame := *f
		if paused {
			frame.Lines = nil
			frame.Partial, frame.PartialHex, frame.PartialRule = "", "", ""
		} else {
			if version != 0 && cursor != 0 && epoch == f.Epoch && f.FirstID != 0 && cursor >= f.FirstID-1 && cursor <= f.Lines[len(f.Lines)-1].ID {
				frame.Delta = true
				frame.Lines = f.Lines[cursor+1-f.FirstID:]
			}
			if len(f.highlights) > 0 && len(frame.Lines) > 0 {
				frame.Lines = append([]stream.Line(nil), frame.Lines...)
				highlight(frame.Lines, f.highlights)
			}
		}
		v.Frame = &frame
	}
	// The desktop must name the same writer whose status it displays.
	rec := channelRecording(e.record.Load())
	v.Recording, v.RecordingID, v.RecordingFinished = rec.Recording, rec.ID, rec.Finished
	return v
}

// CaptureIndex is ordered with Mark and WaitForLog. Reading the last UI frame
// here would allow a previously observed fault to pass the next test's gate.
func (e *Engine) CaptureIndex() (CaptureIndex, error) {
	var index CaptureIndex
	err := e.dispatch(func(w *worker) {
		index.Captures, index.LastID = w.detector.Summaries()
		index.Cursor = Cursor{w.seq, w.framer.PendingBytes(), w.generation}
		index.Suppressed = w.detector.Suppressed
		index.DroppedBytes = e.dropped.Load()
	}, true)
	return index, err
}

func (e *Engine) Capture(id uint64) (stream.Capture, error) {
	var c stream.Capture
	var ok bool
	err := e.dispatch(func(w *worker) { c, ok = w.detector.Capture(id) }, true)
	if err != nil {
		return stream.Capture{}, err
	}
	if !ok {
		return stream.Capture{}, fmt.Errorf("capture %d expired or missing", id)
	}
	return c.WithRegisterHints(), nil
}
func (e *Engine) Rules(rules []stream.Rule) error {
	d, err := stream.NewDetector(rules)
	if err != nil {
		return err
	}
	return e.command(func(w *worker) { w.detector.ReplaceRules(d) })
}
func (e *Engine) Highlights(patterns []string) error {
	if len(patterns) > 16 {
		return fmt.Errorf("at most 16 highlight rules")
	}
	rules := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		if len(p) > 512 {
			return fmt.Errorf("highlight regex exceeds 512 bytes")
		}
		r, err := regexp.Compile(p)
		if err != nil {
			return err
		}
		rules = append(rules, r)
	}
	return e.command(func(w *worker) { w.highlights = rules; w.epoch++ })
}
func clearHistory(w *worker) {
	w.detector.ClearHistory(w.framer.PendingBytes() != 0 || w.nextGap != 0)
	w.clearBuffer()
}

func (e *Engine) Clear() error { return e.command(clearHistory) }

// ClearForPoll checks the target inside the ordered command. A reconnect
// can replace a peer even while the caller holds the manual control lock.
func (e *Engine) ClearForPoll(sessionID, connectionID, sourceID uint64) (ClearBoundary, error) {
	var cleared ClearBoundary
	var stale bool
	err := e.command(func(w *worker) {
		s := e.status.Load()
		if s.SessionID != sessionID || s.ConnectionID != connectionID || s.SourceID != sourceID {
			stale = true
			return
		}
		clearHistory(w)
		cleared = w.cleared
	})
	if stale {
		return ClearBoundary{}, errors.New("日志来源已变化，请核对当前日志后再清屏")
	}
	return cleared, err
}

func (e *Engine) History(before uint64) ([]stream.Line, error) {
	page, err := e.Search(Query{Before: before})
	return page.Lines, err
}
func boundLines(lines []stream.Line, budget int) []stream.Line {
	start := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		budget -= len(lines[i].Text) + len(lines[i].Hex)
		if budget < 0 {
			break
		}
		start = i
	}
	return lines[start:]
}
func highlight(lines []stream.Line, rules []*regexp.Regexp) {
	for i := range lines {
		for _, r := range rules {
			if r.MatchString(lines[i].Text) {
				lines[i].Highlight = true
				break
			}
		}
	}
}
func (e *Engine) command(fn func(*worker)) error {
	return e.dispatch(fn, false)
}

func (e *Engine) dispatch(fn func(*worker), query bool) error {
	e.control.Lock()
	defer e.control.Unlock()
	if e.closed {
		return fmt.Errorf("engine closed")
	}
	e.dispatchLocked(fn, query)
	return nil
}

func (e *Engine) dispatchLocked(fn func(*worker), query bool) {
	done := make(chan struct{})
	e.input <- packet{command: fn, query: query, ack: done}
	<-done
}
func (e *Engine) StartRecording(path string) error {
	_, err := e.startRecording(func() (*recorder, error) { return newRecorder(path) })
	return err
}

func (e *Engine) StartRecordingAt(root *os.Root, name string) (Recording, error) {
	return e.startRecording(func() (*recorder, error) {
		// The MCP command closes its root as soon as this method returns.
		dir, err := root.OpenRoot(filepath.Dir(name))
		if err != nil {
			return nil, fmt.Errorf("raw log: %w", err)
		}
		return newRecorderAt(dir, filepath.Base(name))
	})
}

func (e *Engine) startRecording(create func() (*recorder, error)) (Recording, error) {
	e.control.Lock()
	if e.closed {
		e.control.Unlock()
		return Recording{}, fmt.Errorf("engine closed")
	}
	if prev := e.record.Load(); prev != nil && prev.active.Load() {
		e.control.Unlock()
		return Recording{}, fmt.Errorf("recording already active")
	}
	if e.status.Load().State == "IMPORTING" {
		e.control.Unlock()
		return Recording{}, fmt.Errorf("读取日志期间无法录制")
	}
	if e.lastRecordingID >= 1<<53-1 {
		e.control.Unlock()
		return Recording{}, errors.New("录制编号已用尽")
	}
	r, err := create()
	if err != nil {
		e.control.Unlock()
		return Recording{}, err
	}
	e.lastRecordingID++
	r.channelRecordID = e.lastRecordingID
	prev := e.record.Swap(r)
	if prev != nil {
		e.retiring.Add(1)
	}
	e.control.Unlock()
	// A previous stop can still be flushing to disk. Never sample the
	// global recorder again for this request, even if another start wins.
	if prev != nil {
		prev.close()
		e.retiring.Done()
	}
	return r.status(), nil
}

// StopRecordingByID retains the displayed writer across a concurrent swap.
// A recording can span multiple connections, including a disconnect.
func (e *Engine) StopRecordingByID(id uint64) error {
	r := e.record.Load()
	if r == nil || id == 0 || id != r.channelRecordID {
		return errors.New("录制已变化，请重新核对当前录制")
	}
	r.close()
	return nil
}

func (e *Engine) StopRecording() Recording {
	// Draining the old recorder must not hold the session-control lock.
	// close is idempotent and the recorder pointer remains valid after a swap.
	if r := e.record.Load(); r != nil {
		r.close()
		return r.status()
	}
	return Recording{}
}
func (e *Engine) process() {
	defer close(e.done)
	makeDetector := stream.NewDetector
	if e.timed {
		makeDetector = stream.NewTimedDetector
	}
	d, err := makeDetector(stream.DefaultRules)
	if err != nil {
		panic(err)
	}
	w := &worker{ring: newLogRing(), detector: d}
	emit := func(b []byte, continued bool) {
		l := w.line(b, continued)
		l.Trigger = w.detector.AddAt(l, w.meta, w.received)
		w.ring.Add(l)
	}
	dirty := true
	var lastTX, lastDropped uint64
	publish := func() {
		if !dirty && lastTX == e.tx.Load() && lastDropped == e.dropped.Load() {
			return
		}
		dirty = false
		lastTX = e.tx.Load()
		lastDropped = e.dropped.Load()
		w.version++
		summaries, _ := w.detector.Summaries()
		lines := boundLines(w.ring.Tail(400), 256<<10)
		var firstID uint64
		if len(lines) > 0 {
			firstID = lines[0].ID
		}
		partial := w.framer.Preview()
		var rule string
		if partial != "" {
			rule = w.detector.Preview(partial)
		}
		spanLines, spanMS := w.bufferSpan()
		e.frame.Store(&Frame{
			Cleared: w.cleared, Version: w.version, Epoch: w.epoch, LastID: w.seq, FirstID: firstID, Lines: lines, highlights: w.highlights,
			Partial: partial, PartialHex: w.framer.PreviewHex(), PartialRule: rule,
			Stats: Stats{RX: e.rx.Load(), TX: e.tx.Load(), DroppedBytes: e.dropped.Load(),
				Evicted: w.ring.Evicted, Lines: w.ring.Len(), Memory: w.ring.Bytes(), Suppressed: w.detector.Suppressed,
				SpanLines: spanLines, SpanMS: spanMS},
			Captures: summaries,
		})
	}
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case p, ok := <-e.input:
			dirty = dirty || !p.query
			// Wake all readers without sending any data or waiting on them.
			// Their scan command will run after this packet has been ingested.
			if !p.query && w.changed != nil {
				close(w.changed)
				w.changed = nil
			}
			if !ok {
				w.framer.Flush(emit)
				w.detector.Boundary("application closed")
				publish()
				return
			}
			if p.command != nil {
				p.command(w)
				if !p.query {
					publish()
				}
				if p.ack != nil {
					close(p.ack)
				}
				continue
			}
			if p.gap > 0 {
				w.generation++
				w.detector.Boundary(fmt.Sprintf("INGEST_GAP: %d bytes", p.gap))
				// A fragment before a dropped block cannot complete a crash window.
				w.framer.Flush(func(b []byte, _ bool) { w.ring.Add(w.line(b, true)) })
				w.nextGap += p.gap
			}
			if p.boundary != "" {
				if w.detector.Timed() && !p.received.IsZero() {
					w.expireCapture(p.received, 0, true)
				}
				w.framer.Flush(emit)
				w.detector.Boundary(p.boundary)
				w.previousLine = time.Time{}
				if p.meta != nil {
					w.detector.SetTimed(p.timed)
					// Config.Validate checked this before the link opened.
					w.framer.Codec, _ = stream.NewTextCodec(p.meta["receive_encoding"])
				}
				w.linkEnd = ""
				if p.meta == nil && w.meta != nil && w.meta["transport"] != "file" {
					w.linkEnd = p.boundary
				}
				w.meta = p.meta
				w.reset = p.reset
				w.resets = p.resets
				if p.meta != nil {
					w.generation++
				}
				if p.meta != nil && w.ring.Len() > 0 {
					w.nextSession = p.meta["transport"] + " · " + p.meta["endpoint"]
				}
				publish()
				if p.ack != nil {
					close(p.ack)
				}
				continue
			}
			if p.replay != 0 || (p.reset > w.reset && w.meta["transport"] == "rtt") {
				w.generation++
				w.framer.Flush(emit)
				if p.replay == newConnection {
					w.detector.Boundary("new connection")
					w.nextSession = "新连接 · " + w.meta["endpoint"]
				} else {
					w.detector.Boundary("Target reset")
					w.nextSession = "目标复位 · " + w.meta["endpoint"]
				}
				w.reset = p.reset
			}
			if len(p.data) > 0 {
				if w.detector.Timed() && !p.received.IsZero() {
					// A later RTT reset may already be queued. Do not apply
					// its generation to this earlier packet.
					w.expireCapture(p.received, 0, false)
				}
				w.received, w.stamp = p.received, ""
				w.framer.Feed(p.data, emit)
			}
		case <-tick.C:
			if w.detector.Timed() && e.idleCapture(w, time.Now()) {
				dirty = true
			}
			publish()
		}
	}
}

// Sample time before checking the single producer and queue, in that
// order. A read that starts after these checks cannot predate the sample.
func (e *Engine) idleCapture(w *worker, at time.Time) bool {
	if e.readPending.Load() {
		return false
	}
	gap := e.gapPending.Load()
	if len(e.input) != 0 {
		return false
	}
	return w.expireCapture(at, gap, true)
}

func (w *worker) expireCapture(at time.Time, gap uint64, checkReset bool) bool {
	reason := ""
	if gap > 0 {
		reason = fmt.Sprintf("INGEST_GAP: %d bytes", gap)
	} else if checkReset && w.resets != nil && w.resets.Load() > w.reset {
		reason = "Target reset"
	} else if w.framer.PendingBytes() != 0 {
		reason = "pending fragment"
	}
	return w.detector.Expire(at, reason)
}
