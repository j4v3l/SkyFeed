package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/j4v3l/SkyFeed/internal/config"
	"github.com/j4v3l/SkyFeed/internal/discord"
)

// The management protocol has its own listener and mux. Nothing in this file
// is registered with the health server, agent ingress or default HTTP mux.
type controlHandler func(context.Context, discord.ControlRequest) discord.ControlResponse

func (handle controlHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if r.RequestURI != "/v1/control" || r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Content-Encoding") != "" || r.Header.Get("Origin") != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	q, err := discord.DecodeControlRequest(body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
	defer cancel()
	data, err := json.Marshal(handle(ctx, q))
	if err != nil || len(data) > 128<<10 {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(data)
}

type privateListener struct {
	*net.UnixListener
	uid   uint32
	slots chan struct{}
}

type localConn struct {
	net.Conn
	once    sync.Once
	release func()
}

func (c *localConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(c.release)
	return err
}

func (l *privateListener) Accept() (net.Conn, error) {
	for {
		c, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		if !controlPeer(c, l.uid) {
			_ = c.Close()
			continue
		}
		select {
		case l.slots <- struct{}{}:
			return &localConn{Conn: c, release: func() { <-l.slots }}, nil
		default:
			_ = c.Close()
		}
	}
}

func serveControl(ctx context.Context, cfg config.Administration, handle controlHandler) error {
	if cfg.Socket == "" {
		return nil
	}
	l, err := openControlSocket(cfg.Socket, cfg.PeerUser)
	if err != nil {
		return err
	}
	defer l.Close()
	server := &http.Server{
		Handler: handle, ReadHeaderTimeout: time.Second, ReadTimeout: 2 * time.Second, WriteTimeout: 8 * time.Second, IdleTimeout: time.Second,
		MaxHeaderBytes: 2048, ErrorLog: log.New(io.Discard, "", 0),
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	server.SetKeepAlivesEnabled(false)
	stopped := make(chan error, 1)
	go func() { stopped <- server.Serve(l) }()
	select {
	case <-ctx.Done():
		closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := server.Shutdown(closeCtx); err != nil {
			_ = server.Close()
		}
		<-stopped
		return nil
	case err := <-stopped:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
