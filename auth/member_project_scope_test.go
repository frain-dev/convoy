package auth

import "testing"

func TestRoleAllowsMemberProject(t *testing.T) {
	for _, typ := range []RoleType{RoleProjectAdmin, RoleProjectViewer} {
		legacy := Role{Type: typ}
		assigned := Role{Type: typ, Project: "assigned"}
		if !legacy.AllowsMemberProject("assigned") || !legacy.AllowsMemberProject("other") {
			t.Errorf("legacy %s membership changed", typ)
		}
		if !assigned.AllowsMemberProject("assigned") || assigned.AllowsMemberProject("other") || assigned.AllowsMemberProject("") {
			t.Errorf("explicit %s membership does not match its project", typ)
		}
	}
	if !(Role{Type: RoleOrganisationAdmin, Project: "assigned"}).AllowsMemberProject("other") {
		t.Fatal("organisation role unexpectedly restricted")
	}
}
