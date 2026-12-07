// Package config holds environment-driven settings and datapack naming.
package config

import (
	"os"
	"path/filepath"
)

type Config struct {
	// Home is the extension's folder in Meko's data folder (<MEKO_HOME>/extensions/voyager-migration-factory): the
	// factory database, extracted sources, outputs, the artifact cache and the server socket.
	Home string
	// PackPrefix is prepended to every datapack name (for test isolation).
	PackPrefix string
	// Addr is the TCP address the factory UI and API also listen on (besides the socket).
	Addr string
}

// MekoHome is Meko's data folder: MEKO_HOME (set by Meko on every extension command), else ~/.meko.
func MekoHome() string {
	if v := os.Getenv("MEKO_HOME"); v != "" {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".meko")
}

func Load() Config {
	c := Config{
		Home:       env("MF_HOME", filepath.Join(MekoHome(), "extensions", "voyager-migration-factory")),
		PackPrefix: os.Getenv("MF_PACK_PREFIX"),
		Addr:       env("MF_ADDR", "127.0.0.1:7790"),
	}
	c.Home, _ = filepath.Abs(c.Home)
	return c
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// DBPath is the factory's SQLite database.
func (c Config) DBPath() string { return c.Path("factory.db") }

// Socket is the unix socket the server listens on; Meko's web listener proxies /ext/voyager-migration-factory/ to it.
func (c Config) Socket() string { return c.Path("run", "server.sock") }

// TranslationsPack is the datapack of global translation rules, shared by every project. A
// project's own datapacks are named by mf.Env (PolicyPack, GapsPack, FleetPack).
func (c Config) TranslationsPack() string { return c.PackPrefix + "translations/sqlserver" }

func (c Config) Path(parts ...string) string {
	return filepath.Join(append([]string{c.Home}, parts...)...)
}
