package agent

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/j4v3l/SkyFeed/internal/domain"
	"github.com/j4v3l/SkyFeed/internal/state"
	"github.com/j4v3l/SkyFeed/internal/storage"
	"github.com/j4v3l/SkyFeed/internal/storage/sqlite"
)

// Keep both ends on loopback and trust only the ephemeral proxy certificate.
// Exercise normal enrollment, delivery and key replacement across real HTTP
// connections, the durable repository and the in-memory aggregate.
func TestHTTPSFeederLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	root := t.TempDir()
	repo, err := sqlite.Open(ctx, filepath.Join(root, "central.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()
	if err := repo.EnsureGuild(ctx, 42); err != nil {
		t.Fatal(err)
	}
	registry := state.NewFeederManager(time.Second)
	ingress, err := NewIngressServer(IngressConfig{Addr: "127.0.0.1:0", Workers: 1}, repo, registry, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); ingress.worker(ctx) }()
	defer func() { cancel(); <-done }()
	receiver := httptest.NewServer(ingress.Handler())
	defer receiver.Close()
	target, err := url.Parse(receiver.URL)
	if err != nil {
		t.Fatal(err)
	}
	proxy := httptest.NewTLSServer(httputil.NewSingleHostReverseProxy(target))
	defer proxy.Close()
	newAgent := func() *Client {
		t.Helper()
		client, err := NewClient(proxy.URL, filepath.Join(root, "agent"), false)
		if err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(proxy.Certificate())
		transport := client.httpClient.Transport.(*http.Transport)
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
		t.Cleanup(client.Close)
		return client
	}
	feeder := storage.Feeder{GuildID: 42, Descriptor: domain.FeederDescriptor{ID: "east", DisplayName: "East Field", Enabled: true, SourceKind: domain.FeederSourceAgent}}
	invite := func(initial bool) string {
		t.Helper()
		code := rand.Text() + rand.Text()
		hash := sha256.Sum256([]byte(code))
		now := time.Now().UTC()
		invitation := storage.FeederEnrollment{FeederID: feeder.Descriptor.ID, TokenHash: hash[:], CreatedAt: now, ExpiresAt: now.Add(time.Minute)}
		if initial {
			if err := repo.CreateInvitedFeeder(ctx, feeder, invitation, 1); err != nil {
				t.Fatal(err)
			}
		} else if err := repo.CreateFeederEnrollment(ctx, invitation); err != nil {
			t.Fatal(err)
		}
		return code
	}
	send := func(client *Client, icao string) error {
		now := time.Now().UTC()
		return client.Send(ctx, &domain.Snapshot{SourceGeneratedAt: now, FetchedAt: now, ActiveProvider: domain.ProviderReadsb,
			Health:   domain.Health{Aircraft: domain.SourceHealth{Status: domain.HealthHealthy}},
			Aircraft: []domain.Aircraft{{ICAO: icao}}})
	}
	assertPublished := func(icao string, sequence uint64) {
		t.Helper()
		db, err := repo.Feeder(ctx, feeder.Descriptor.ID)
		if err != nil || db.LastSequence != sequence {
			t.Fatalf("sequence=%d, err=%v", db.LastSequence, err)
		}
		aggregate := registry.Rebuild()
		if len(aggregate.Aircraft) != 1 || aggregate.Aircraft[0].ICAO != icao || len(aggregate.Aircraft[0].SeenBy) != 1 || aggregate.Aircraft[0].SeenBy[0] != feeder.Descriptor.ID {
			t.Fatalf("unexpected aircraft after sequence %d", sequence)
		}
	}
	client := newAgent()
	code := invite(true)
	if _, err := client.Enroll(ctx, code); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Enroll(ctx, code); err == nil {
		t.Fatal("consumed invitation accepted twice")
	}
	if err := send(client, "ABC123"); err != nil {
		t.Fatal(err)
	}
	assertPublished("ABC123", 1)
	client.Close()
	restarted := newAgent()
	if cred, err := restarted.LoadCredentials(); err != nil || cred.Sequence != 1 {
		t.Fatalf("restart sequence=%d, err=%v", cred.Sequence, err)
	}
	if err := send(restarted, "ABC124"); err != nil {
		t.Fatal(err)
	}
	assertPublished("ABC124", 2)

	if err := repo.RevokeFeeder(ctx, feeder.Descriptor.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	registry.Remove(feeder.Descriptor.ID)
	if err := send(restarted, "ABC125"); err == nil {
		t.Fatal("revoked sender published")
	}
	if got := registry.Rebuild(); len(got.Aircraft) != 0 {
		t.Fatal("retained revoked observations")
	}
	if _, err := restarted.Enroll(ctx, invite(false)); err != nil {
		t.Fatal(err)
	}
	if err := send(restarted, "ABC126"); err != nil {
		t.Fatalf("first delivery after reenrollment: %v", err)
	}
	assertPublished("ABC126", 1)

	// The enrollment CLI can also replace the credentials on disk.
	if err := repo.RevokeFeeder(ctx, feeder.Descriptor.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	registry.Remove(feeder.Descriptor.ID)
	if err := send(restarted, "ABC127"); err == nil {
		t.Fatal("second revoked sender published")
	}
	pending := restarted.pending
	if _, err := restarted.LoadCredentials(); err != nil || pending == nil || restarted.pending != pending {
		t.Fatal("reload lost an unchanged pending delivery")
	}
	replacement := newAgent()
	if _, err := replacement.Enroll(ctx, invite(false)); err != nil {
		t.Fatal(err)
	}
	if _, err := restarted.LoadCredentials(); err != nil {
		t.Fatal(err)
	}
	if err := send(restarted, "ABC128"); err != nil {
		t.Fatalf("first delivery after new credential file: %v", err)
	}
	assertPublished("ABC128", 1)
}
