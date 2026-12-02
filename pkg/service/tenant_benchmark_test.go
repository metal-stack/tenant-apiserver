package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"testing"

	sq "github.com/Masterminds/squirrel"
	"github.com/jmoiron/sqlx"
	v1 "github.com/metal-stack/tenant-api/go/tenant/api/v1"
	"github.com/metal-stack/tenant-apiserver/pkg/datastore/postgres"
	"github.com/metal-stack/tenant-apiserver/test/pg"
	"github.com/stretchr/testify/require"
)

const (
	benchTenants        = 10_000
	benchProjects       = 20_000
	benchProjectMembers = 50_000
	benchTenantMembers  = 30_000
)

// BenchmarkFindParticipatingProjects compares the queries of FindParticipatingProjects with and without the
// participation lookup indexes and with and without prepared statements on a seeded dataset.
//
//	go test ./pkg/service -run '^$' -bench FindParticipatingProjects -benchmem
func BenchmarkFindParticipatingProjects(b *testing.B) {
	log := slog.New(slog.DiscardHandler)

	container, db := pg.StartPostgres(log, b)
	b.Cleanup(func() {
		_ = db.Close()
		_ = container.Terminate(context.Background())
	})

	seedParticipations(b, db)

	type result struct {
		Project                      *v1.Project
		TenantMembershipAnnotations  []byte `db:"tenant_membership_annotations"`
		ProjectMembershipAnnotations []byte `db:"project_membership_annotations"`
	}

	var (
		input   = map[string]any{"tenantId": "t42", "namespace": ""}
		queries = []sq.SelectBuilder{queryDirectProjectParticipations, queryInheritedProjectParticipations}
	)

	// mirrors FindParticipatingProjects, but allows to choose between prepared and unprepared execution
	find := func(ctx context.Context, stmts *postgres.StatementCache) (int, error) {
		res := map[string]map[string]string{}
		resultFn := func(e result) error {
			annotations := map[string]string{}
			for _, raw := range [][]byte{e.TenantMembershipAnnotations, e.ProjectMembershipAnnotations} {
				if raw != nil {
					if err := json.Unmarshal(raw, &annotations); err != nil {
						return err
					}
				}
			}
			res[e.Project.Meta.Id] = annotations
			return nil
		}

		for _, q := range queries {
			var err error
			if stmts != nil {
				err = postgres.RunPreparedQuery(ctx, log, stmts, q, input, resultFn)
			} else {
				err = postgres.RunQuery(ctx, log, db, q, input, resultFn)
			}
			if err != nil {
				return 0, err
			}
		}

		return len(res), nil
	}

	run := func(prepared bool) func(b *testing.B) {
		return func(b *testing.B) {
			var stmts *postgres.StatementCache
			if prepared {
				stmts = postgres.NewStatementCache(db)
				b.Cleanup(func() { _ = stmts.Close() })
			}

			// sanity check and warm up (prepares the statements in the prepared case)
			n, err := find(b.Context(), stmts)
			require.NoError(b, err)
			require.NotZero(b, n)

			for b.Loop() {
				if _, err := find(b.Context(), stmts); err != nil {
					b.Fatal(err)
				}
			}
		}
	}

	b.Run("indexes/prepared", run(true))
	b.Run("indexes/unprepared", run(false))

	for _, idx := range []string{"projectmembers_tenant_namespace_idx", "tenantmembers_member_namespace_idx", "projects_tenant_idx"} {
		_, err := db.Exec("DROP INDEX " + idx)
		require.NoError(b, err)
	}
	_, err := db.Exec("ANALYZE")
	require.NoError(b, err)

	b.Run("no-indexes/prepared", run(true))
	b.Run("no-indexes/unprepared", run(false))
}

// seedParticipations inserts a deterministic dataset. Ids are chosen such that the unique membership indexes are not violated.
func seedParticipations(b *testing.B, db *sqlx.DB) {
	stmts := []string{
		fmt.Sprintf(`INSERT INTO tenants (id, tenant)
		 SELECT 't' || i, jsonb_build_object('meta', jsonb_build_object('id', 't' || i), 'name', 'tenant ' || i)
		 FROM generate_series(0, %d - 1) i`, benchTenants),
		fmt.Sprintf(`INSERT INTO projects (id, project)
		 SELECT 'p' || i, jsonb_build_object('meta', jsonb_build_object('id', 'p' || i), 'name', 'project ' || i, 'tenant_id', 't' || (i %% %d))
		 FROM generate_series(0, %d - 1) i`, benchTenants, benchProjects),
		fmt.Sprintf(`INSERT INTO projectmembers (id, projectmember)
		 SELECT 'pm' || i, jsonb_build_object(
		   'meta', jsonb_build_object('id', 'pm' || i, 'annotations', jsonb_build_object('role', 'viewer')),
		   'project_id', 'p' || (i %% %[2]d),
		   'tenant_id', 't' || ((i * 7 + i / %[2]d) %% %[1]d))
		 FROM generate_series(0, %[3]d - 1) i`, benchTenants, benchProjects, benchProjectMembers),
		fmt.Sprintf(`INSERT INTO tenantmembers (id, tenantmember)
		 SELECT 'tm' || i, jsonb_build_object(
		   'meta', jsonb_build_object('id', 'tm' || i, 'annotations', jsonb_build_object('role', 'editor')),
		   'tenant_id', 't' || (i %% %[1]d),
		   'member_id', 't' || ((i * 13 + i / %[1]d + 1) %% %[1]d))
		 FROM generate_series(0, %[2]d - 1) i`, benchTenants, benchTenantMembers),
		`ANALYZE`,
	}

	for _, stmt := range stmts {
		_, err := db.Exec(stmt)
		require.NoError(b, err)
	}
}
