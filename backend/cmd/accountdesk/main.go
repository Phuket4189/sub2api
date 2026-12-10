package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/repository"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
	"golang.org/x/net/netutil"
)

func fileText(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errConfig
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return "", errConfig
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) > limit {
		return "", errConfig
	}
	return strings.TrimSpace(string(b)), nil
}
func secret(name string) (string, error) {
	v, path := os.Getenv(name), os.Getenv(name+"_FILE")
	if (v == "") == (path == "") {
		return "", errConfig
	}
	if path != "" {
		return fileText(path, 8192)
	}
	return v, nil
}

func openPrivate(raw string) (*sql.DB, error) {
	// No implicit PGHOST, PGSERVICE, credentials or session options from the host.
	for _, v := range os.Environ() {
		name, _, _ := strings.Cut(v, "=")
		if strings.HasPrefix(name, "PG") {
			return nil, errConfig
		}
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.User == nil || u.User.Username() == "" || u.Hostname() == "" || u.Path != "/accountdesk" || u.Fragment != "" {
		return nil, errConfig
	}
	if pw, _ := u.User.Password(); pw == "" {
		return nil, errConfig
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return nil, errConfig
	}
	for k, v := range q {
		if k != "sslmode" || len(v) != 1 {
			return nil, errConfig
		}
	}
	switch q.Get("sslmode") {
	case "disable", "require", "verify-full":
	case "":
		q.Set("sslmode", "require")
	default:
		return nil, errConfig
	}
	q.Set("search_path", "public")
	q.Set("connect_timeout", "3")
	q.Set("statement_timeout", "5000")
	q.Set("application_name", "accountdesk")
	u.RawQuery = q.Encode()
	conn, err := pq.NewConnector(u.String())
	if err != nil {
		return nil, errConfig
	}
	conn.Dialer(privateDialer{})
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(3)
	db.SetMaxIdleConns(1)
	db.SetConnMaxLifetime(10 * time.Minute)
	return db, nil
}

type queryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

const versionSQL = `SELECT version FROM public.accountdesk_schema_version WHERE singleton AND current_database()='accountdesk'`

func schemaCheck(ctx context.Context, q queryer) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var v int
	if err := q.QueryRowContext(ctx, versionSQL).Scan(&v); err != nil || v != 1 {
		return errors.New("accountdesk schema v1 required")
	}
	// Resolve the columns without opening any rows, including private material.
	var empty bool
	if err := q.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT id,owner_id,account,account_key,note,has_mailbox,sealed_material,created_at FROM public.account_desk_intake LIMIT 0)`).Scan(&empty); err != nil || !empty {
		return errors.New("accountdesk table is not ready")
	}
	return nil
}
func migrate(ctx context.Context, db *sql.DB, path string) error {
	sqlText, err := fileText(path, 64<<10)
	if err != nil {
		return errors.New("invalid accountdesk migration file")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return errors.New("private migration connection unavailable")
	}
	defer tx.Rollback()
	var exists bool
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(751490112)`); err != nil {
		return errors.New("private migration lock failed")
	}
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass('public.accountdesk_schema_version') IS NOT NULL`).Scan(&exists); err != nil {
		return errors.New("private migration preflight failed")
	}
	if !exists {
		if _, err = tx.ExecContext(ctx, sqlText); err != nil {
			return errors.New("migration requires an empty private accountdesk database")
		}
	}
	if err = schemaCheck(ctx, tx); err != nil {
		return err
	}
	if err = ensureLedger(ctx, tx); err != nil {
		return err
	}
	if err = ensurePlatform(ctx, tx); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, auditDDL); err != nil {
		return errors.New("private audit migration failed")
	}
	if err = tx.Commit(); err != nil {
		return errors.New("private migration commit failed")
	}
	return nil
}
func listenAddr() (string, error) {
	addr := os.Getenv("ACCOUNTDESK_LISTEN")
	if addr == "" {
		return "127.0.0.1:8091", nil
	}
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || ap.Port() == 0 {
		return "", errConfig
	}
	if !ap.Addr().IsLoopback() && !(ap.Addr().IsUnspecified() && os.Getenv("ACCOUNTDESK_CONTAINER") == "1") {
		return "", errConfig
	}
	return addr, nil
}
func run(args []string) error {
	if !(len(args) == 1 && args[0] == "serve" || len(args) == 2 && args[0] == "migrate") {
		return errors.New("usage: accountdesk serve | accountdesk migrate /path/to/desk-schema.sql")
	}
	dsn, err := secret("ACCOUNTDESK_DSN")
	if err != nil {
		return errors.New("missing or ambiguous ACCOUNTDESK_DSN source")
	}
	db, err := openPrivate(dsn)
	if err != nil {
		return errConfig
	}
	defer db.Close()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if args[0] == "migrate" {
		bounded, done := context.WithTimeout(ctx, 15*time.Second)
		defer done()
		return migrate(bounded, db, args[1])
	}
	addr, err := listenAddr()
	if err != nil {
		return err
	}
	trusted, err := proxyPrefix(os.Getenv("ACCOUNTDESK_TRUSTED_PROXY"))
	if err != nil {
		return err
	}
	core, err := newCore(os.Getenv("ACCOUNTDESK_CORE_URL"), trusted)
	if err != nil {
		return err
	}
	defer core.http.CloseIdleConnections()
	k, err := secret("ACCOUNTDESK_ENCRYPTION_KEY")
	if err != nil {
		return errors.New("missing or ambiguous ACCOUNTDESK_ENCRYPTION_KEY source")
	}
	var cfg config.Config
	cfg.Totp.EncryptionKey = k
	enc, err := repository.NewAESEncryptor(&cfg)
	if err != nil {
		return errors.New("invalid dedicated accountdesk encryption key")
	}
	ready := func(ctx context.Context) error {
		if err := schemaCheck(ctx, db); err != nil {
			return err
		}
		var ok bool
		if err := db.QueryRowContext(ctx, ledgerReady).Scan(&ok); err != nil || !ok {
			return errors.New("private ledger extension required")
		}
		if err := db.QueryRowContext(ctx, auditReady).Scan(&ok); err != nil || !ok {
			return errors.New("private audit migration required")
		}
		return platformSchemaCheck(ctx, db)
	}
	if err := ready(ctx); err != nil {
		return err
	}
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	svc := service.NewAccountDeskService(service.NewEntAccountDeskStore(client), nil, enc, nil)
	gin.SetMode(gin.ReleaseMode)
	runtime := newRuntime(core, svc, ready)
	runtime.auditDB = db
	runtime.link = persistLink(db)
	runtime.platform, err = newPlatformManager(ctx, db, enc, core)
	if err != nil {
		return errors.New("invalid platform worker configuration")
	}
	srv := &http.Server{Handler: runtime, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 12 * time.Second, IdleTimeout: 20 * time.Second, MaxHeaderBytes: 16 << 10, ErrorLog: log.New(io.Discard, "", 0)}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return errors.New("accountdesk listener unavailable")
	}
	defer ln.Close()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		drain, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		if srv.Shutdown(drain) != nil {
			_ = srv.Close()
		}
	}()
	err = srv.Serve(netutil.LimitListener(ln, 24))
	cancel()
	<-stopped
	if err != nil && !errors.Is(err, http.ErrServerClosed) {
		return errors.New("accountdesk listener stopped")
	}
	return nil
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
