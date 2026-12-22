package organisation_members

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/frain-dev/convoy/auth"
)

func TestIsSoleOrganisationAdminScopeChanges(t *testing.T) {
	db, ctx := setupTestDB(t)
	svc := createOrgMemberService(t, db)
	owner := seedUser(t, db, "sso-owner@example.com")
	other := seedUser(t, db, "other@example.com")

	check := func(userID string, expected bool) {
		t.Helper()
		allowed, err := svc.IsSoleOrganisationAdmin(ctx, userID)
		require.NoError(t, err)
		require.Equal(t, expected, allowed)
	}

	check(owner.UID, false) // Zero organisations.
	first := seedOrganisation(t, db, owner.UID)
	member := seedOrganisationMember(t, db, first.UID, owner.UID, auth.Role{Type: auth.RoleOrganisationAdmin})
	check(owner.UID, true)
	check(other.UID, false)

	_, err := db.GetConn().Exec(ctx, "UPDATE convoy.organisations SET disabled_at = now() WHERE id = $1", first.UID)
	require.NoError(t, err)
	check(owner.UID, false) // A disabled sole organisation never grants access.
	_, err = db.GetConn().Exec(ctx, "UPDATE convoy.organisations SET disabled_at = NULL WHERE id = $1", first.UID)
	require.NoError(t, err)
	check(owner.UID, true)

	// An uncommitted topology change is invisible. Once committed, a new
	// authorization decision must see both organisations and deny delegation.
	second := seedOrganisation(t, db, other.UID)
	_, err = db.GetConn().Exec(ctx, "UPDATE convoy.organisations SET deleted_at = now() WHERE id = $1", second.UID)
	require.NoError(t, err)
	tx, err := db.GetConn().Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, "UPDATE convoy.organisations SET deleted_at = NULL WHERE id = $1", second.UID)
	require.NoError(t, err)
	check(owner.UID, true)
	require.NoError(t, tx.Commit(ctx))
	check(owner.UID, false)

	_, err = db.GetConn().Exec(ctx, "UPDATE convoy.organisations SET disabled_at = now() WHERE id = $1", second.UID)
	require.NoError(t, err)
	check(owner.UID, false) // A disabled second organisation still counts.
	_, err = db.GetConn().Exec(ctx, "UPDATE convoy.organisations SET deleted_at = now() WHERE id = $1", second.UID)
	require.NoError(t, err)
	check(owner.UID, true)

	member.Role.Type = auth.RoleBillingAdmin
	require.NoError(t, svc.UpdateOrganisationMember(ctx, member))
	check(owner.UID, false)
	member.Role.Type = auth.RoleOrganisationAdmin
	require.NoError(t, svc.UpdateOrganisationMember(ctx, member))
	require.NoError(t, svc.DeleteOrganisationMember(ctx, member.UID, first.UID))
	check(owner.UID, false)
}
