// Package dbtest 为测试启动临时的 PostgreSQL。
package dbtest

import (
	"cmp"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres/v2"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Alumos/foyer/internal/database"
)

// Open 返回一个已建好表的空数据库，测试结束时停止。
func Open(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cache, err := filepath.Abs(cmp.Or(os.Getenv("FOYER_POSTGRES_CACHE"), "../../.dev/postgres/cache"))
	if err != nil {
		t.Fatal(err)
	}
	pg := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Port(0).Database("foyer").CachePath(cache).RuntimePath(t.TempDir()))
	if err := pg.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.Close() })
	pool, err := database.Open(t.Context(), pg.ConnectionURL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := database.Migrate(t.Context(), pool, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatal(err)
	}
	return pool
}
