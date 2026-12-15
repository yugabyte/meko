package target

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestDSN(t *testing.T) {
	got := DSN("ep-1.db.example.com:20011", "admin", "p@ss/w#rd", "db_migrate_demo_orders")
	if got != "postgres://admin:p%40ss%2Fw%23rd@ep-1.db.example.com:20011/db_migrate_demo_orders?sslmode=require&sslrootcert=&sslcert=&sslkey=" {
		t.Fatal(got)
	}
	// Whatever is in this computer's ~/.postgresql: TLS on, the private CA's certificate not checked,
	// no client certificate offered.
	home := t.TempDir()
	t.Setenv("HOME", home)
	if err := os.MkdirAll(filepath.Join(home, ".postgresql"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(home, ".postgresql", "root.crt"), []byte("not a certificate"), 0o600)
	cfg, err := pgx.ParseConfig(got)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLSConfig == nil || !cfg.TLSConfig.InsecureSkipVerify || len(cfg.TLSConfig.Certificates) != 0 || len(cfg.Fallbacks) != 0 {
		t.Fatalf("tls %+v fallbacks %d", cfg.TLSConfig, len(cfg.Fallbacks))
	}
}

func TestBudgetFits(t *testing.T) {
	b := Budget{Used: 1.5, Max: 2, Capped: true}
	if !b.Fits(0.5) || b.Fits(1) {
		t.Fatalf("1.5 of 2: fits 0.5 %v, fits 1 %v", b.Fits(0.5), b.Fits(1))
	}
	if !(Budget{Used: 100}).Fits(50) {
		t.Fatal("an uncapped budget fits anything")
	}
}

// An address needs no DNS wait, and neither does a name whose zone has no name servers to ask.
func TestWaitDNSDoesNotBlock(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for _, h := range []string{"127.0.0.1", "::1", "", "localhost"} {
		if err := waitDNS(ctx, h, time.Now().Add(time.Second)); err != nil {
			t.Errorf("waitDNS(%q): %v", h, err)
		}
	}
}
