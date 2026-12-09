package service

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"uuid"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/google/go-cmp/cmp"
	"github.com/jmoiron/sqlx"
	"github.com/metal-stack/tenant-api/go/client"
	apiv1 "github.com/metal-stack/tenant-api/go/tenant/api/v1"
	"github.com/metal-stack/tenant-api/go/tenant/api/v1/apiv1connect"
	"github.com/metal-stack/tenant-apiserver/pkg/datastore/postgres"
	"github.com/metal-stack/tenant-apiserver/test/pg"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	testpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
)

func startTenantApiserverWithPostgres(t testing.TB, log *slog.Logger) (client.Client, func()) {
	ctx := t.Context()

	postgres, err := testpostgres.Run(ctx,
		"postgres:18-alpine",
		testpostgres.WithPassword("password"),
		testpostgres.BasicWaitStrategies(),
		testcontainers.WithTmpfs(map[string]string{"/var/lib/postgresql": "rw"}),
		testcontainers.WithName(containerName(t)),
	)
	require.NoError(t, err)

	connectionString, err := postgres.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	db, err := sqlx.Open("postgres", connectionString)
	require.NoError(t, err)

	closer := func() {
		_ = postgres.Terminate(ctx)
	}

	return startTenantApiserverWithDB(t, log, closer, db)
}

func startTenantApiserverWithDB(t testing.TB, log *slog.Logger, dbcloser func(), db *sqlx.DB) (client.Client, func()) {
	log = log.WithGroup("tenant-apiserver")

	err := postgres.InitTables(log, db, pg.AllEntities()...)
	require.NoError(t, err)

	var (
		pcs = postgres.New(log, db, &apiv1.ProjectConfig{})
		ps  = postgres.New(log, db, &apiv1.Project{})
		pms = postgres.New(log, db, &apiv1.ProjectMember{})
		tcs = postgres.New(log, db, &apiv1.TenantConfig{})
		ts  = postgres.New(log, db, &apiv1.Tenant{})
		tms = postgres.New(log, db, &apiv1.TenantMember{})

		projectConfigService = NewProjectConfigService(log, pcs, ps)
		projectService       = NewProjectService(log, ps, pcs, pms, ts)
		projectMemberService = NewProjectMemberService(log, ps, pms, ts)
		tenantConfigService  = NewTenantConfigService(log, tcs, ts)
		tenantService        = NewTenantService(db, log, ts, tcs, tms)
		tenantMemberService  = NewTenantMemberService(log, ts, tms)
		versionService       = NewVersionService()
	)

	srv := connect.NewServer()
	apiv1connect.RegisterProjectConfigServiceHandler(srv, projectConfigService)
	apiv1connect.RegisterProjectServiceHandler(srv, projectService)
	apiv1connect.RegisterProjectMemberServiceHandler(srv, projectMemberService)
	apiv1connect.RegisterTenantConfigServiceHandler(srv, tenantConfigService)
	apiv1connect.RegisterTenantServiceHandler(srv, tenantService)
	apiv1connect.RegisterTenantMemberServiceHandler(srv, tenantMemberService)
	apiv1connect.RegisterVersionServiceHandler(srv, versionService)

	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv, connecthttp.WithReadMaxBytes(0))

	server := httptest.NewUnstartedServer(mux)
	server.EnableHTTP2 = true
	server.StartTLS()
	closer := func() {
		dbcloser()
		server.Close()
	}

	log.Debug("connecting to", "url", server.URL)

	client, err := client.New(&client.DialConfig{
		Transport: server.Client().Transport,
		BaseURL:   server.URL,
		Log:       log,
	})
	require.NoError(t, err)

	return client, closer
}

func containerName(t testing.TB) string {
	containerUUID := uuid.New().String()
	suffix, _, _ := strings.Cut(containerUUID, "-")
	return t.Name() + "-" + suffix
}

func IgnoreUnexported() cmp.Option {
	// the exporter opt allows all unexported fields: https://github.com/google/go-cmp/pull/176
	return cmp.Exporter(func(reflect.Type) bool { return true })
}
