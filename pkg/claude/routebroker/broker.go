package routebroker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// PublisherAuth is the M1 identity presented by a publisher-side helper when
// it attaches its route channel. Every field is checked by the authority;
// route IDs and display names are never treated as interchangeable.
type PublisherAuth struct {
	RouteID          string
	AgentID          string
	ConvID           string
	LaunchGeneration string
	GroupGeneration  int64
	// FlowWindow advertises that the endpoint implements WINDOW credit
	// (see flow.go) with this receive window; 0 means it does not. It is a
	// channel capability, not identity: authorizers ignore it. The broker
	// never lets more than this many bytes be outstanding toward the
	// endpoint, whatever it grants.
	FlowWindow int
}

// ConsumerAuth is the M1 lease identity presented by a consumer-side helper.
// A lease is intentionally distinct from the publisher route identity.
type ConsumerAuth struct {
	LeaseID          string
	RouteID          string
	AgentID          string
	ConvID           string
	LaunchGeneration string
	GroupGeneration  int64
	// FlowWindow: see PublisherAuth.
	FlowWindow int
}

// Authorizer is the narrow seam to M1's route/lease authority. Authorize is
// called before a channel is accepted and again periodically while it is
// attached. Implementations must fail closed for withdrawn routes, closed or
// stale leases, publisher loss, membership changes, and launch-generation
// changes. No route payload is supplied to this interface.
type Authorizer interface {
	AuthorizePublisher(context.Context, PublisherAuth) error
	AuthorizeConsumer(context.Context, ConsumerAuth) error
}

// Config bounds each resource the broker can retain. The first engine stays
// in agentd rather than adding a subprocess: frames are synchronously bounded
// at the protocol edge and each stream has a small finite outbound queue. A
// slow attached channel eventually hits WriteTimeout and is closed; it never
// creates an unbounded agentd queue.
type Config struct {
	Authorizer Authorizer

	MaxFramePayload          int
	MaxConnectionsPerRoute   int
	MaxConnectionsPerAgent   int
	MaxConsumersPerRoute     int
	MaxQueuedFramesPerStream int
	WriteTimeout             time.Duration
	AuthorityCheckInterval   time.Duration
	// AuthorityTicker, when set, paces each channel's authority checks
	// instead of a ticker every AuthorityCheckInterval (which still bounds
	// each check). It is called once per attached channel; the returned stop
	// is called when the channel's watcher ends. Tests use it to run checks
	// at chosen points rather than on the wall clock.
	AuthorityTicker func() (<-chan time.Time, func())

	Logger  *slog.Logger
	OnEvent func(Event)
}

const (
	defaultMaxConnectionsPerRoute = 64
	defaultMaxConnectionsPerAgent = 128
	defaultMaxConsumersPerRoute   = 32
	defaultQueuedFramesPerStream  = 4
	// flowQueuedFramesPerStream bounds a flow-controlled stream's queue in
	// frames. Its bytes are already bounded by credit, and both endpoints
	// read their channels promptly, so this only has to absorb a burst of
	// small frames between the broker's read and its write.
	flowQueuedFramesPerStream     = 256
	defaultWriteTimeout           = 5 * time.Second
	defaultAuthorityCheckInterval = 250 * time.Millisecond
	tombstoneTTL                  = 30 * time.Second
	// maxSlowAuthorityChecks is how many authority checks in a row may run
	// out of time (AuthorityCheckInterval) before a channel fails closed.
	maxSlowAuthorityChecks = 3
)

var (
	ErrClosed            = errors.New("route broker is closed")
	ErrUnauthorized      = errors.New("route broker channel is unauthorized")
	ErrPublisherAttached = errors.New("route broker publisher channel already attached")
	ErrRouteLimit        = errors.New("route broker route connection limit reached")
	ErrAgentLimit        = errors.New("route broker agent connection limit reached")
	ErrConsumerLimit     = errors.New("route broker consumer limit reached")
	ErrBackpressure      = errors.New("route broker stream backpressure limit reached")
	ErrAuthorityRevoked  = errors.New("route broker authority was revoked")
)

// Event is metadata-only observability. Bytes counts are useful for capacity
// diagnosis; Payload is deliberately absent so route bytes cannot enter logs,
// callbacks, or persistence through this package.
type Event struct {
	Kind        string
	Role        string
	RouteID     string
	AgentID     string
	LeaseID     string
	StreamID    uint64
	Connections int
	Bytes       int
	Error       string
}

// Metrics is a point-in-time view of broker counters. Counters contain no
// payload contents and are reset when the daemon restarts.
type Metrics struct {
	Routes              uint64
	PublisherChannels   uint64
	ConsumerChannels    uint64
	Streams             uint64
	BytesForwarded      uint64
	FramesForwarded     uint64
	RejectedConnections uint64
	RejectedStreams     uint64
}

// Broker is an in-process, route-scoped multiplexing engine. It has no
// listener and does not persist route state; platform endpoint adapters own
// the authenticated channel that they pass to AttachPublisher/AttachConsumer.
type Broker struct {
	authorizer               Authorizer
	maxFramePayload          int
	maxConnectionsPerRoute   int
	maxConnectionsPerAgent   int
	maxConsumersPerRoute     int
	maxQueuedFramesPerStream int
	writeTimeout             time.Duration
	authorityCheckInterval   time.Duration
	authorityTicker          func() (<-chan time.Time, func())
	logger                   *slog.Logger
	onEvent                  func(Event)

	mu     sync.Mutex
	closed bool
	routes map[string]*routeState
	// Broker-wide accounting prevents one agent from multiplying its budget
	// by opening streams on several routes. All changes happen under b.mu.
	agentStreams map[string]int
	wg           sync.WaitGroup

	routesMetric              atomic.Uint64
	publishersMetric          atomic.Uint64
	consumersMetric           atomic.Uint64
	streamsMetric             atomic.Uint64
	bytesMetric               atomic.Uint64
	framesMetric              atomic.Uint64
	rejectedConnectionsMetric atomic.Uint64
	rejectedStreamsMetric     atomic.Uint64
}

type routeState struct {
	id           string
	publisher    *session
	consumers    map[*session]struct{}
	streams      map[uint64]*stream
	nextStreamID uint64
	tombstones   map[uint64]streamTombstone
}

type role uint8

const (
	rolePublisher role = iota + 1
	roleConsumer
)

func (r role) string() string {
	if r == rolePublisher {
		return "publisher"
	}
	return "consumer"
}

type session struct {
	broker        *Broker
	role          role
	route         *routeState
	publisherAuth PublisherAuth
	consumerAuth  ConsumerAuth
	conn          net.Conn
	ctx           context.Context
	cancel        context.CancelFunc
	closed        sync.Once
	detached      bool

	writeMu   sync.Mutex
	writersMu sync.Mutex
	writers   map[uint64]*streamWriter
}

type stream struct {
	globalID            uint64
	localID             uint64
	consumer            *session
	agentID             string
	consumerHalfClosed  bool
	publisherHalfClosed bool
	// reclaimed marks the stream as already retired by a dual half-close, so
	// the two session loops cannot both act on the same second half-close.
	reclaimed bool
	// flow is set when both channels negotiated flow control. toPublisher
	// and toConsumer are each direction's outstanding credit, so a sender
	// that exceeds what its receiver granted is caught here, at its own
	// channel, before it can fill the receiver's queue.
	flow                    bool
	toPublisher, toConsumer *credit
}

// queueCap is the writer queue bound for this stream's frames.
func (b *Broker) queueCap(s *stream) int {
	if s.flow {
		return max(flowQueuedFramesPerStream, b.maxQueuedFramesPerStream)
	}
	return b.maxQueuedFramesPerStream
}

type streamTombstone struct {
	consumer  *session
	localID   uint64
	expiresAt time.Time
}

type outbound struct {
	frame    Frame
	terminal bool
	// queued is the flow credit this DATA frame counts against while it
	// waits in the queue; nil when not flow-controlled.
	queued *credit
}

type streamWriter struct {
	session *session
	id      uint64
	ctx     context.Context
	cancel  context.CancelFunc
	queue   chan outbound
}

type pendingClose struct {
	stream    *stream
	publisher *session
}

// New constructs an in-process broker. An Authorizer is required: transport
// channels must not be accepted without M1 authority proof.
func New(cfg Config) (*Broker, error) {
	if cfg.Authorizer == nil {
		return nil, fmt.Errorf("route broker: %w", ErrUnauthorized)
	}
	if cfg.MaxFramePayload <= 0 {
		cfg.MaxFramePayload = defaultFrameLength
	}
	if cfg.MaxConnectionsPerRoute <= 0 {
		cfg.MaxConnectionsPerRoute = defaultMaxConnectionsPerRoute
	}
	if cfg.MaxConnectionsPerAgent <= 0 {
		cfg.MaxConnectionsPerAgent = defaultMaxConnectionsPerAgent
	}
	if cfg.MaxConsumersPerRoute <= 0 {
		cfg.MaxConsumersPerRoute = defaultMaxConsumersPerRoute
	}
	if cfg.MaxQueuedFramesPerStream <= 0 {
		cfg.MaxQueuedFramesPerStream = defaultQueuedFramesPerStream
	}
	if cfg.WriteTimeout <= 0 {
		cfg.WriteTimeout = defaultWriteTimeout
	}
	if cfg.AuthorityCheckInterval <= 0 {
		cfg.AuthorityCheckInterval = defaultAuthorityCheckInterval
	}
	if cfg.AuthorityTicker == nil {
		interval := cfg.AuthorityCheckInterval
		cfg.AuthorityTicker = func() (<-chan time.Time, func()) {
			ticker := time.NewTicker(interval)
			return ticker.C, ticker.Stop
		}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Broker{
		authorizer:               cfg.Authorizer,
		maxFramePayload:          cfg.MaxFramePayload,
		maxConnectionsPerRoute:   cfg.MaxConnectionsPerRoute,
		maxConnectionsPerAgent:   cfg.MaxConnectionsPerAgent,
		maxConsumersPerRoute:     cfg.MaxConsumersPerRoute,
		maxQueuedFramesPerStream: cfg.MaxQueuedFramesPerStream,
		writeTimeout:             cfg.WriteTimeout,
		authorityCheckInterval:   cfg.AuthorityCheckInterval,
		authorityTicker:          cfg.AuthorityTicker,
		logger:                   logger,
		onEvent:                  cfg.OnEvent,
		routes:                   make(map[string]*routeState),
		agentStreams:             make(map[string]int),
	}, nil
}

// AttachPublisher authenticates and serves one publisher channel until its
// peer exits, authority is revoked, or the broker is closed. The call is
// intended to run in the adapter's goroutine and returns after cleanup.
func (b *Broker) AttachPublisher(ctx context.Context, auth PublisherAuth, conn net.Conn) error {
	return b.AttachPublisherReady(ctx, auth, conn, nil)
}

// AttachPublisherReady is AttachPublisher with a registration barrier. ready is
// called exactly once and before the channel is served: with nil once the
// session owns the route, or with the failure that stopped it from attaching.
// A caller that hands out consumer endpoints must wait for it; otherwise a
// consumer racing this goroutine is answered "publisher unavailable" and its
// connection is torn down even though the route was accepted. ready runs on
// the attaching goroutine ahead of the serve loop, so it must not block.
func (b *Broker) AttachPublisherReady(ctx context.Context, auth PublisherAuth, conn net.Conn, ready func(error)) error {
	if ready == nil {
		ready = func(error) {}
	}
	if conn == nil {
		err := fmt.Errorf("route broker: nil publisher channel")
		ready(err)
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := b.authorizer.AuthorizePublisher(ctx, auth); err != nil {
		b.rejectedConnectionsMetric.Add(1)
		b.emit(Event{Kind: "publisher-rejected", Role: rolePublisher.string(), RouteID: auth.RouteID, AgentID: auth.AgentID, Error: "authority refused"})
		_ = conn.Close()
		err = fmt.Errorf("%w: publisher: %v", ErrUnauthorized, err)
		ready(err)
		return err
	}
	s := b.newSession(ctx, rolePublisher, auth, ConsumerAuth{}, conn)
	// Serialize admission and wait-group registration with Close. No Add
	// may race Wait after Close has observed an empty broker.
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		s.close()
		ready(ErrClosed)
		return ErrClosed
	}
	r := b.getRouteLocked(auth.RouteID)
	if r.publisher != nil {
		b.mu.Unlock()
		s.close()
		b.rejectedConnectionsMetric.Add(1)
		ready(ErrPublisherAttached)
		return ErrPublisherAttached
	}
	b.wg.Add(1)
	r.publisher = s
	s.route = r
	b.publishersMetric.Add(1)
	b.mu.Unlock()
	b.emit(Event{Kind: "publisher-attached", Role: rolePublisher.string(), RouteID: auth.RouteID, AgentID: auth.AgentID})
	ready(nil)
	return b.serveSession(s, ctx)
}

// AttachConsumer authenticates and serves one consumer lease channel until
// its peer exits, authority is revoked, or the broker is closed. Multiple
// consumer channels may attach to one route, subject to the configured
// bounded count.
func (b *Broker) AttachConsumer(ctx context.Context, auth ConsumerAuth, conn net.Conn) error {
	return b.attachConsumer(ctx, auth, conn, nil)
}

// AttachConsumerWithReady admits a consumer and invokes ready only after the
// lease has passed authority and capacity admission. Adapters use this seam
// when their transport handshake must not be exposed before the broker has
// reserved the consumer slot.
func (b *Broker) AttachConsumerWithReady(ctx context.Context, auth ConsumerAuth, conn net.Conn, ready func() error) error {
	return b.attachConsumer(ctx, auth, conn, ready)
}

func (b *Broker) attachConsumer(ctx context.Context, auth ConsumerAuth, conn net.Conn, ready func() error) error {
	if conn == nil {
		return fmt.Errorf("route broker: nil consumer channel")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := b.authorizer.AuthorizeConsumer(ctx, auth); err != nil {
		b.rejectedConnectionsMetric.Add(1)
		b.emit(Event{Kind: "consumer-rejected", Role: roleConsumer.string(), RouteID: auth.RouteID, AgentID: auth.AgentID, LeaseID: auth.LeaseID, Error: "authority refused"})
		_ = conn.Close()
		return fmt.Errorf("%w: consumer: %v", ErrUnauthorized, err)
	}
	s := b.newSession(ctx, roleConsumer, PublisherAuth{}, auth, conn)
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		s.close()
		return ErrClosed
	}
	r := b.getRouteLocked(auth.RouteID)
	if len(r.consumers) >= b.maxConsumersPerRoute {
		b.mu.Unlock()
		s.close()
		b.rejectedConnectionsMetric.Add(1)
		return ErrConsumerLimit
	}
	b.wg.Add(1)
	r.consumers[s] = struct{}{}
	s.route = r
	consumerCount := len(r.consumers)
	b.consumersMetric.Add(1)
	b.mu.Unlock()
	if ready != nil {
		if err := ready(); err != nil {
			s.close()
			b.detach(s)
			b.wg.Done()
			b.rejectedConnectionsMetric.Add(1)
			return err
		}
	}
	b.emit(Event{Kind: "consumer-attached", Role: roleConsumer.string(), RouteID: auth.RouteID, AgentID: auth.AgentID, LeaseID: auth.LeaseID, Connections: consumerCount})
	return b.serveSession(s, ctx)
}

// Close closes every attached channel and waits for their forwarding loops to
// leave. It is safe to call more than once and is the daemon shutdown seam.
func (b *Broker) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	var sessions []*session
	for _, r := range b.routes {
		if r.publisher != nil {
			sessions = append(sessions, r.publisher)
		}
		for s := range r.consumers {
			sessions = append(sessions, s)
		}
	}
	b.mu.Unlock()
	for _, s := range sessions {
		s.close()
	}
	b.wg.Wait()
	b.emit(Event{Kind: "broker-closed"})
	return nil
}

// PublisherAttached reports whether a route currently has a live data channel.
// A durable ready route alone is not evidence that its namespace helper attached.
func (b *Broker) PublisherAttached(routeID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	route := b.routes[routeID]
	return !b.closed && route != nil && route.publisher != nil && route.publisher.ctx.Err() == nil
}

// Metrics returns bounded in-memory counters for diagnostics. It does not
// expose route payloads or connection contents.
func (b *Broker) Metrics() Metrics {
	return Metrics{
		Routes:              b.routesMetric.Load(),
		PublisherChannels:   b.publishersMetric.Load(),
		ConsumerChannels:    b.consumersMetric.Load(),
		Streams:             b.streamsMetric.Load(),
		BytesForwarded:      b.bytesMetric.Load(),
		FramesForwarded:     b.framesMetric.Load(),
		RejectedConnections: b.rejectedConnectionsMetric.Load(),
		RejectedStreams:     b.rejectedStreamsMetric.Load(),
	}
}

func (b *Broker) newSession(ctx context.Context, r role, publisher PublisherAuth, consumer ConsumerAuth, conn net.Conn) *session {
	if ctx == nil {
		ctx = context.Background()
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	return &session{broker: b, role: r, publisherAuth: publisher, consumerAuth: consumer, conn: conn, ctx: sessionCtx, cancel: cancel, writers: make(map[uint64]*streamWriter)}
}

func (b *Broker) getRouteLocked(id string) *routeState {
	r := b.routes[id]
	if r == nil {
		r = &routeState{id: id, consumers: make(map[*session]struct{}), streams: make(map[uint64]*stream), tombstones: make(map[uint64]streamTombstone), nextStreamID: 1}
		b.routes[id] = r
		b.routesMetric.Add(1)
	}
	return r
}

func (b *Broker) serveSession(s *session, callerCtx context.Context) error {
	defer b.wg.Done()
	// The authority watcher is part of the session: it must be gone before
	// the session counts as done, so Close does not return while a check is
	// still reading the authority's store.
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		s.watchAuthority()
	}()
	defer func() {
		s.cancel()
		<-watcherDone
		b.detach(s)
	}()

	for {
		frame, err := ReadFrame(s.conn, b.maxFramePayload)
		if err != nil {
			if s.ctx.Err() != nil || errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
				return nil
			}
			b.emit(Event{Kind: "channel-error", Role: s.role.string(), RouteID: s.routeID(), AgentID: s.agentID(), LeaseID: s.leaseID(), Error: "frame read failed"})
			return err
		}
		if err := b.handleFrame(s, frame); err != nil {
			if errors.Is(err, ErrBackpressure) {
				b.emit(Event{Kind: "channel-backpressure", Role: s.role.string(), RouteID: s.routeID(), AgentID: s.agentID(), LeaseID: s.leaseID(), StreamID: frame.Stream, Error: "bounded queue full"})
			}
			s.close()
			return err
		}
	}
}

func (s *session) watchAuthority() {
	ticks, stop := s.broker.authorityTicker()
	defer stop()
	slowChecks := 0
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticks:
			checkCtx, cancel := context.WithTimeout(s.ctx, s.broker.authorityCheckInterval)
			var err error
			if s.role == rolePublisher {
				err = s.broker.authorizer.AuthorizePublisher(checkCtx, s.publisherAuth)
			} else {
				err = s.broker.authorizer.AuthorizeConsumer(checkCtx, s.consumerAuth)
			}
			// Only the deadline itself is inconclusive: a definite refusal
			// that happened to arrive late is still a refusal.
			timedOut := errors.Is(err, context.DeadlineExceeded) && errors.Is(checkCtx.Err(), context.DeadlineExceeded)
			cancel()
			if err == nil {
				slowChecks = 0
				continue
			}
			// A check that ran out of time said nothing about the
			// authority: a slow store on a loaded daemon must not detach a
			// healthy channel. It is retried on the next tick, and only a
			// run of maxSlowAuthorityChecks fails closed, so a hung
			// authority still cannot keep a channel alive.
			if timedOut && s.ctx.Err() == nil {
				slowChecks++
				if slowChecks < maxSlowAuthorityChecks {
					s.broker.logger.Debug("route broker authority check timed out; retrying", "role", s.role.string(), "route", s.routeID(), "consecutive", slowChecks)
					continue
				}
			}
			s.broker.emit(Event{Kind: "authority-revoked", Role: s.role.string(), RouteID: s.routeID(), AgentID: s.agentID(), LeaseID: s.leaseID(), Error: "authority no longer valid"})
			s.close()
			return
		}
	}
}

func (s *session) close() {
	s.closed.Do(func() {
		s.cancel()
		_ = s.conn.Close()
	})
}

func (s *session) routeID() string {
	if s.role == rolePublisher {
		return s.publisherAuth.RouteID
	}
	return s.consumerAuth.RouteID
}

func (s *session) agentID() string {
	if s.role == rolePublisher {
		return s.publisherAuth.AgentID
	}
	return s.consumerAuth.AgentID
}

func (s *session) leaseID() string {
	if s.role == roleConsumer {
		return s.consumerAuth.LeaseID
	}
	return ""
}

func (b *Broker) handleFrame(s *session, frame Frame) error {
	if s.role == rolePublisher {
		return b.handlePublisherFrame(s, frame)
	}
	return b.handleConsumerFrame(s, frame)
}

func (b *Broker) handleConsumerFrame(s *session, frame Frame) error {
	switch frame.Kind {
	case KindOpen:
		if len(frame.Payload) != 0 {
			return fmt.Errorf("%w: OPEN payload must be empty", ErrProtocol)
		}
		return b.openStream(s, frame.Stream)
	case KindPing:
		return s.enqueue(0, Frame{Kind: KindPong}, false)
	case KindPong:
		return nil
	case KindData, KindHalfClose, KindClose, KindWindow:
		return b.forwardFromConsumer(s, frame)
	default:
		return fmt.Errorf("%w: consumer sent frame kind %d", ErrProtocol, frame.Kind)
	}
}

func (b *Broker) handlePublisherFrame(s *session, frame Frame) error {
	switch frame.Kind {
	case KindPing:
		return s.enqueue(0, Frame{Kind: KindPong}, false)
	case KindPong:
		return nil
	case KindOpenOK, KindOpenError, KindData, KindHalfClose, KindClose, KindWindow:
		return b.forwardFromPublisher(s, frame)
	default:
		return fmt.Errorf("%w: publisher sent frame kind %d", ErrProtocol, frame.Kind)
	}
}

func (b *Broker) openStream(consumer *session, localID uint64) error {
	if localID == 0 {
		return ErrInvalidStreamID
	}
	b.mu.Lock()
	r := consumer.route
	if r == nil || b.closed {
		b.mu.Unlock()
		return ErrClosed
	}
	b.pruneTombstonesLocked(r)
	for _, existing := range r.streams {
		if existing.consumer == consumer && existing.localID == localID {
			b.mu.Unlock()
			_ = consumer.enqueue(localID, Frame{Kind: KindOpenError, Stream: localID, Payload: []byte(OpenErrorDuplicateStream)}, true)
			b.rejectedStreamsMetric.Add(1)
			return nil
		}
	}
	for _, tombstone := range r.tombstones {
		if tombstone.consumer == consumer && tombstone.localID == localID {
			b.mu.Unlock()
			_ = consumer.enqueue(localID, Frame{Kind: KindOpenError, Stream: localID, Payload: []byte(OpenErrorDuplicateStream)}, true)
			b.rejectedStreamsMetric.Add(1)
			return nil
		}
	}
	if r.publisher == nil {
		b.mu.Unlock()
		if err := consumer.enqueue(localID, Frame{Kind: KindOpenError, Stream: localID, Payload: []byte(OpenErrorPublisherUnavailable)}, true); err != nil {
			return err
		}
		b.rejectedStreamsMetric.Add(1)
		return nil
	}
	if len(r.streams) >= b.maxConnectionsPerRoute {
		b.mu.Unlock()
		if err := consumer.enqueue(localID, Frame{Kind: KindOpenError, Stream: localID, Payload: []byte(OpenErrorRouteLimit)}, true); err != nil {
			return err
		}
		b.rejectedStreamsMetric.Add(1)
		return nil
	}
	agentID := consumer.consumerAuth.AgentID
	if b.agentStreams[agentID] >= b.maxConnectionsPerAgent {
		b.mu.Unlock()
		if err := consumer.enqueue(localID, Frame{Kind: KindOpenError, Stream: localID, Payload: []byte(OpenErrorAgentLimit)}, true); err != nil {
			return err
		}
		b.rejectedStreamsMetric.Add(1)
		return nil
	}
	globalID := r.nextStreamID
	r.nextStreamID++
	stream := &stream{globalID: globalID, localID: localID, consumer: consumer, agentID: agentID}
	if pw, cw := r.publisher.publisherAuth.FlowWindow, consumer.consumerAuth.FlowWindow; pw > 0 && cw > 0 {
		stream.flow = true
		stream.toPublisher = newCredit(pw)
		stream.toConsumer = newCredit(cw)
	}
	r.streams[globalID] = stream
	b.agentStreams[agentID]++
	publisher := r.publisher
	streamCount := len(r.streams)
	b.streamsMetric.Add(1)
	b.mu.Unlock()
	b.emit(Event{Kind: "stream-open", Role: roleConsumer.string(), RouteID: r.id, AgentID: agentID, LeaseID: consumer.consumerAuth.LeaseID, StreamID: globalID, Connections: streamCount})
	open := Frame{Kind: KindOpen, Stream: globalID}
	if stream.flow {
		open.Payload = []byte(OpenFlowControl)
	}
	if err := publisher.enqueueCap(globalID, open, false, b.queueCap(stream)); err != nil {
		if errors.Is(err, ErrBackpressure) {
			b.rejectedStreamsMetric.Add(1)
			publisher.close()
			return nil
		}
		b.removeStream(stream, false, false)
		return err
	}
	return nil
}

func (b *Broker) forwardFromConsumer(consumer *session, frame Frame) error {
	b.mu.Lock()
	stream, tombstone := b.findConsumerStreamLocked(consumer, frame.Stream)
	if stream == nil {
		b.mu.Unlock()
		// A grant can trail an orderly end by as long as the receiver
		// takes to deliver the tail, long after the tombstone expired.
		if tombstone || frame.Kind == KindWindow {
			return nil
		}
		return fmt.Errorf("%w: unknown consumer stream", ErrProtocol)
	}
	publisher := stream.consumer.route.publisher
	if forward, err := b.flowLocked(stream, frame, stream.toPublisher, stream.toConsumer); !forward {
		b.mu.Unlock()
		return err
	}
	reclaim := false
	if frame.Kind == KindHalfClose {
		stream.consumerHalfClosed = true
		reclaim = b.claimStreamReclaimLocked(stream)
	}
	queueCap := b.queueCap(stream)
	queued := dataCredit(stream.toPublisher, frame)
	item := outbound{frame: Frame{Kind: frame.Kind, Stream: stream.globalID, Payload: frame.Payload}, terminal: frame.Kind == KindClose, queued: queued}
	var err error
	// Publish the HALF_CLOSE to its writer before the opposite session can
	// observe both half-close flags and queue the terminal CLOSE. Enqueue
	// never waits for channel I/O; b.mu -> writersMu is also used by detach.
	if frame.Kind == KindHalfClose && publisher != nil {
		err = publisher.enqueueOut(stream.globalID, item, queueCap)
	}
	b.mu.Unlock()
	if publisher == nil {
		return ErrClosed
	}
	if frame.Kind != KindHalfClose {
		err = publisher.enqueueOut(stream.globalID, item, queueCap)
	}
	if err != nil {
		if errors.Is(err, ErrBackpressure) {
			b.rejectedStreamsMetric.Add(1)
			publisher.close()
			return nil
		}
		return err
	}
	if frame.Kind == KindClose {
		b.removeStream(stream, true, false)
	} else if reclaim {
		b.reclaimHalfClosedStream(stream, publisher)
	}
	return nil
}

func (b *Broker) forwardFromPublisher(publisher *session, frame Frame) error {
	b.mu.Lock()
	r := publisher.route
	if r == nil || r.publisher != publisher {
		b.mu.Unlock()
		return ErrClosed
	}
	b.pruneTombstonesLocked(r)
	stream := r.streams[frame.Stream]
	if stream == nil {
		_, tombstoned := r.tombstones[frame.Stream]
		b.mu.Unlock()
		if tombstoned || frame.Kind == KindWindow {
			return nil // see forwardFromConsumer
		}
		return fmt.Errorf("%w: unknown publisher stream", ErrProtocol)
	}
	if forward, err := b.flowLocked(stream, frame, stream.toConsumer, stream.toPublisher); !forward {
		b.mu.Unlock()
		return err
	}
	payload := frame.Payload
	if frame.Kind == KindOpenOK {
		// The broker, not the publisher, tells the consumer whether the
		// stream is flow-controlled: only it knows both channels.
		payload = nil
		if stream.flow {
			payload = []byte(OpenFlowControl)
		}
	}
	reclaim := false
	if frame.Kind == KindHalfClose {
		stream.publisherHalfClosed = true
		reclaim = b.claimStreamReclaimLocked(stream)
	}
	consumer := stream.consumer
	localID := stream.localID
	queueCap := b.queueCap(stream)
	queued := dataCredit(stream.toConsumer, frame)
	item := outbound{frame: Frame{Kind: frame.Kind, Stream: localID, Payload: payload}, terminal: frame.Kind == KindClose || frame.Kind == KindOpenError, queued: queued}
	var err error
	// Keep the half-close flag and its queued notice atomic with respect to
	// reclamation by the consumer's session (see forwardFromConsumer).
	if frame.Kind == KindHalfClose {
		err = consumer.enqueueOut(localID, item, queueCap)
	}
	b.mu.Unlock()
	if frame.Kind != KindHalfClose {
		err = consumer.enqueueOut(localID, item, queueCap)
	}
	if err != nil {
		if errors.Is(err, ErrBackpressure) {
			b.rejectedStreamsMetric.Add(1)
			consumer.close()
			return nil
		}
		if errors.Is(err, ErrClosed) {
			// The consumer is closing but not yet detached. That ends its
			// own streams only: failing the publisher here would cut every
			// other consumer of the route. Its detach retires the stream
			// and tells the publisher.
			return nil
		}
		return err
	}
	if frame.Kind == KindClose || frame.Kind == KindOpenError {
		b.removeStream(stream, false, true)
	} else if reclaim {
		b.reclaimHalfClosedStream(stream, publisher)
	}
	return nil
}

// flowLocked applies a sender's frame to the stream's credit: DATA spends
// the sender's own credit (out), WINDOW grants the opposite direction's
// (in). It reports whether the frame should be forwarded; a false with a
// nil error drops it, and an error fails the sender's channel.
func (b *Broker) flowLocked(s *stream, frame Frame, out, in *credit) (bool, error) {
	switch {
	case frame.Kind == KindWindow:
		if !s.flow {
			return false, nil // nobody on this stream understands it
		}
		n, err := ParseWindow(frame.Payload)
		if err != nil {
			return false, err
		}
		if err := in.grant(n); err != nil {
			return false, err
		}
	case frame.Kind == KindData && s.flow:
		if err := out.spend(len(frame.Payload)); err != nil {
			return false, err
		}
	}
	return true, nil
}

// claimStreamReclaimLocked reports whether this caller is the one that must
// retire a stream whose two directions have now both half-closed. Each session
// loop can reach the second half-close, so the claim — rather than the flag
// pair alone — is what makes reclamation, and its accounting, happen once.
func (b *Broker) claimStreamReclaimLocked(s *stream) bool {
	if !s.consumerHalfClosed || !s.publisherHalfClosed || s.reclaimed {
		return false
	}
	s.reclaimed = true
	return true
}

// reclaimHalfClosedStream retires a stream that both directions have finished
// with. An ordinary request/response ends exactly this way and neither endpoint
// has a reason to send CLOSE, so waiting for one holds the completed stream on
// the route and agent budgets until the whole channel detaches — enough
// short-lived exchanges then exhaust the route and healthy opens are refused.
//
// Both endpoints are told, because the reclamation is what releases their own
// local sockets. The notice is queued behind the half-close that triggered it,
// so each peer still observes the orderly shutdown before the stream ends.
func (b *Broker) reclaimHalfClosedStream(stream *stream, publisher *session) {
	consumer := stream.consumer
	globalID := stream.globalID
	localID := stream.localID
	// Both writers keep their queues: each is about to receive a terminal
	// CLOSE, which flushes what it still holds and then retires the writer.
	b.removeStream(stream, true, true)
	if publisher != nil {
		if err := publisher.enqueue(globalID, Frame{Kind: KindClose, Stream: globalID}, true); err != nil && errors.Is(err, ErrBackpressure) {
			publisher.close()
		}
	}
	if consumer != nil {
		if err := consumer.enqueue(localID, Frame{Kind: KindClose, Stream: localID}, true); err != nil && errors.Is(err, ErrBackpressure) {
			consumer.close()
		}
	}
}

func (b *Broker) findConsumerStreamLocked(consumer *session, localID uint64) (*stream, bool) {
	r := consumer.route
	if r == nil {
		return nil, false
	}
	b.pruneTombstonesLocked(r)
	for _, stream := range r.streams {
		if stream.consumer == consumer && stream.localID == localID {
			return stream, false
		}
	}
	for _, tombstone := range r.tombstones {
		if tombstone.consumer == consumer && tombstone.localID == localID {
			return nil, true
		}
	}
	return nil, false
}

func (b *Broker) pruneTombstonesLocked(r *routeState) {
	now := time.Now()
	for id, tombstone := range r.tombstones {
		if !tombstone.expiresAt.After(now) {
			delete(r.tombstones, id)
		}
	}
}

func (b *Broker) addTombstoneLocked(r *routeState, stream *stream) {
	b.pruneTombstonesLocked(r)
	maxTombstones := b.maxConnectionsPerRoute * 2
	if maxTombstones < 16 {
		maxTombstones = 16
	}
	for len(r.tombstones) >= maxTombstones {
		var oldestID uint64
		var oldest time.Time
		for id, tombstone := range r.tombstones {
			if oldestID == 0 || tombstone.expiresAt.Before(oldest) {
				oldestID = id
				oldest = tombstone.expiresAt
			}
		}
		delete(r.tombstones, oldestID)
	}
	r.tombstones[stream.globalID] = streamTombstone{
		consumer:  stream.consumer,
		localID:   stream.localID,
		expiresAt: time.Now().Add(tombstoneTTL),
	}
}

func (b *Broker) decrementAgentStreamLocked(agentID string) {
	if b.agentStreams[agentID] > 1 {
		b.agentStreams[agentID]--
	} else {
		delete(b.agentStreams, agentID)
	}
}

// removeStream removes routing state immediately. A keep*Writer flag is used
// when the terminal frame was just queued to that destination: its small
// writer queue must remain alive long enough to flush that CLOSE/OPEN_ERROR.
// The opposite writer is cancelled immediately, so a closed stream cannot
// retain a goroutine or queued payload.
func (b *Broker) removeStream(stream *stream, keepPublisherWriter, keepConsumerWriter bool) {
	b.mu.Lock()
	if stream.consumer == nil || stream.consumer.route == nil {
		b.mu.Unlock()
		return
	}
	r := stream.consumer.route
	if current := r.streams[stream.globalID]; current != stream {
		b.mu.Unlock()
		return
	}
	delete(r.streams, stream.globalID)
	b.decrementAgentStreamLocked(stream.agentID)
	b.addTombstoneLocked(r, stream)
	b.streamsMetric.Add(^uint64(0))
	publisher := r.publisher
	b.mu.Unlock()
	if !keepConsumerWriter {
		stream.consumer.removeWriter(stream.localID)
	}
	if publisher != nil && !keepPublisherWriter {
		publisher.removeWriter(stream.globalID)
	}
	b.emit(Event{Kind: "stream-closed", Role: roleConsumer.string(), RouteID: r.id, AgentID: stream.agentID, LeaseID: stream.consumer.consumerAuth.LeaseID, StreamID: stream.globalID})
}

func (b *Broker) detach(s *session) {
	b.mu.Lock()
	if s.detached {
		b.mu.Unlock()
		return
	}
	s.detached = true
	r := s.route
	if r == nil {
		b.mu.Unlock()
		return
	}
	var notifyPublisher []pendingClose
	var closeConsumers []*session
	if s.role == rolePublisher {
		if r.publisher == s {
			r.publisher = nil
		}
		for consumer := range r.consumers {
			closeConsumers = append(closeConsumers, consumer)
		}
		for id, stream := range r.streams {
			delete(r.streams, id)
			b.decrementAgentStreamLocked(stream.agentID)
			b.addTombstoneLocked(r, stream)
			b.streamsMetric.Add(^uint64(0))
			stream.consumer.removeWriter(stream.localID)
		}
	} else {
		delete(r.consumers, s)
		for id, stream := range r.streams {
			if stream.consumer != s {
				continue
			}
			delete(r.streams, id)
			b.decrementAgentStreamLocked(stream.agentID)
			b.addTombstoneLocked(r, stream)
			b.streamsMetric.Add(^uint64(0))
			publisher := r.publisher
			notifyPublisher = append(notifyPublisher, pendingClose{stream: stream, publisher: publisher})
		}
	}
	if len(r.consumers) == 0 && r.publisher == nil && len(r.streams) == 0 {
		delete(b.routes, r.id)
		b.routesMetric.Add(^uint64(0))
	}
	b.mu.Unlock()

	if s.role == rolePublisher {
		for _, consumer := range closeConsumers {
			consumer.close()
		}
		b.emit(Event{Kind: "publisher-detached", Role: rolePublisher.string(), RouteID: r.id, AgentID: s.agentID()})
	} else {
		for _, pending := range notifyPublisher {
			if pending.publisher != nil {
				if err := pending.publisher.enqueue(pending.stream.globalID, Frame{Kind: KindClose, Stream: pending.stream.globalID}, true); err != nil && errors.Is(err, ErrBackpressure) {
					pending.publisher.close()
				}
			}
		}
		b.emit(Event{Kind: "consumer-detached", Role: roleConsumer.string(), RouteID: r.id, AgentID: s.agentID(), LeaseID: s.leaseID()})
	}
	if s.role == rolePublisher {
		b.publishersMetric.Add(^uint64(0))
	} else {
		b.consumersMetric.Add(^uint64(0))
	}
}

func (s *session) removeWriter(id uint64) {
	s.writersMu.Lock()
	writer := s.writers[id]
	if writer != nil {
		delete(s.writers, id)
		writer.cancel()
	}
	s.writersMu.Unlock()
}

func (s *session) enqueue(id uint64, frame Frame, terminal bool) error {
	return s.enqueueCap(id, frame, terminal, s.broker.maxQueuedFramesPerStream)
}

// enqueueCap is enqueue with the queue bound used if this call creates the
// stream's writer.
func (s *session) enqueueCap(id uint64, frame Frame, terminal bool, queueCap int) error {
	return s.enqueueOut(id, outbound{frame: frame, terminal: terminal}, queueCap)
}

func (s *session) enqueueOut(id uint64, item outbound, queueCap int) error {
	s.writersMu.Lock()
	if s.ctx.Err() != nil {
		s.writersMu.Unlock()
		return ErrClosed
	}
	writer := s.writers[id]
	if writer == nil {
		ctx, cancel := context.WithCancel(s.ctx)
		writer = &streamWriter{session: s, id: id, ctx: ctx, cancel: cancel, queue: make(chan outbound, queueCap)}
		s.writers[id] = writer
		go writer.run()
	}
	select {
	case writer.queue <- item:
		s.writersMu.Unlock()
		return nil
	default:
		s.writersMu.Unlock()
		item.queued.dequeued(len(item.frame.Payload))
		return ErrBackpressure
	}
}

func (w *streamWriter) run() {
	for {
		select {
		case <-w.ctx.Done():
			return
		case item := <-w.queue:
			// Released as it leaves the queue: by the time the receiver
			// has read and delivered these bytes and granted them back,
			// they no longer count against its window here.
			item.queued.dequeued(len(item.frame.Payload))
			if err := w.session.write(item.frame); err != nil {
				w.session.close()
				return
			}
			if item.terminal {
				w.session.finishWriter(w.id, w)
				return
			}
		}
	}
}

func (s *session) finishWriter(id uint64, writer *streamWriter) {
	s.writersMu.Lock()
	if current := s.writers[id]; current == writer {
		delete(s.writers, id)
		writer.cancel()
	}
	s.writersMu.Unlock()
}

func (s *session) write(frame Frame) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.broker.writeTimeout > 0 {
		_ = s.conn.SetWriteDeadline(time.Now().Add(s.broker.writeTimeout))
		defer func() { _ = s.conn.SetWriteDeadline(time.Time{}) }()
	}
	if err := WriteFrame(s.conn, frame, s.broker.maxFramePayload); err != nil {
		return err
	}
	if frame.Kind == KindData {
		s.broker.bytesMetric.Add(uint64(len(frame.Payload)))
		s.broker.framesMetric.Add(1)
	}
	return nil
}

func (b *Broker) emit(event Event) {
	if b.onEvent != nil {
		b.onEvent(event)
	}
	if b.logger != nil && event.Kind != "stream-data" {
		attrs := []any{"role", event.Role, "route_id", event.RouteID, "agent_id", event.AgentID}
		if event.LeaseID != "" {
			attrs = append(attrs, "lease_id", event.LeaseID)
		}
		if event.StreamID != 0 {
			attrs = append(attrs, "stream_id", event.StreamID)
		}
		if event.Connections != 0 {
			attrs = append(attrs, "connections", event.Connections)
		}
		if event.Bytes != 0 {
			attrs = append(attrs, "bytes", event.Bytes)
		}
		if event.Error != "" {
			attrs = append(attrs, "error", event.Error)
		}
		b.logger.Debug("route broker event", append([]any{"event", event.Kind}, attrs...)...)
	}
}
