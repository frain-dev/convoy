package handlers

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy/api/types"
	"github.com/frain-dev/convoy/auth"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/mocks"
)

func TestSSOAdminPortalAccessPolicy(t *testing.T) {
	for _, tc := range []struct {
		name         string
		anonymous    bool
		cloud        bool
		instanceRole bool
		instanceErr  error
		checkSole    bool
		soleAdmin    bool
		soleErr      error
		allowed      bool
	}{
		{name: "unauthenticated", anonymous: true},
		{name: "instance admin on cloud", cloud: true, instanceRole: true, allowed: true},
		{name: "instance admin on self hosted", instanceRole: true, allowed: true},
		{name: "sole org admin on self hosted", checkSole: true, soleAdmin: true, allowed: true},
		{name: "no sole org admin", checkSole: true},
		{name: "cloud non instance admin", cloud: true},
		{name: "instance lookup failure", instanceErr: errors.New("lookup failed")},
		{name: "organisation lookup failure", checkSole: true, soleErr: errors.New("lookup failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, check := range []bool{true, false} {
				ctrl := gomock.NewController(t)
				members := mocks.NewMockOrganisationMemberRepository(ctrl)
				opts := &types.APIOptions{OrgMemberRepo: members}
				opts.Cfg.LicenseKey = "synthetic-license"
				if tc.cloud {
					opts.Cfg.Billing.APIKey = "synthetic-cloud-config"
				}
				var user *datastore.User
				if !tc.anonymous {
					user = &datastore.User{UID: "user-1"}
					instance := members.EXPECT().FetchInstanceAdminByUserID(gomock.Any(), user.UID)
					switch {
					case tc.instanceRole:
						instance.Return(&datastore.OrganisationMember{Role: auth.Role{Type: auth.RoleInstanceAdmin}}, nil)
					case tc.instanceErr != nil:
						instance.Return(nil, tc.instanceErr)
					default:
						instance.Return(nil, datastore.ErrOrgMemberNotFound)
					}
				}
				if tc.checkSole {
					members.EXPECT().IsSoleOrganisationAdmin(gomock.Any(), user.UID).
						Return(tc.soleAdmin, tc.soleErr)
				}

				h := &Handler{A: opts}
				rec := httptest.NewRecorder()
				req := dataPlaneRequest("/ui/saml/admin-portal", user)
				switch {
				case check:
					h.GetSSOAdminPortalAccess(rec, req)
					if !tc.anonymous {
						require.Equal(t, http.StatusOK, rec.Code)
						if tc.allowed {
							require.Contains(t, rec.Body.String(), `"allowed":true`)
						} else {
							require.Contains(t, rec.Body.String(), `"allowed":false`)
						}
					}
				default:
					req.Method = http.MethodPost
					req.Body = http.NoBody
					h.GetSSOAdminPortal(rec, req)
					if tc.allowed {
						// No target origin supplied. An allowed caller reaches input validation, without calling SSO.
						require.Equal(t, http.StatusBadRequest, rec.Code)
						require.Contains(t, rec.Body.String(), "return_url is required")
					} else if !tc.anonymous {
						require.Equal(t, http.StatusForbidden, rec.Code)
					}
				}
				if tc.anonymous {
					require.Equal(t, http.StatusUnauthorized, rec.Code)
				}
				ctrl.Finish()
			}
		})
	}
}

// Test successful setup without a real license, IdP, customer, or hosted service.
func TestSSOAdminPortalOpensForAuthorisedOperators(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cloud bool
	}{
		{name: "single organisation self hosted"},
		{name: "cloud instance administrator", cloud: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"status":true,"data":{"portal_url":"https://sso.example.test/setup","expires_in":300}}`)
			}))
			defer upstream.Close()

			members := mocks.NewMockOrganisationMemberRepository(gomock.NewController(t))
			if tc.cloud {
				members.EXPECT().FetchInstanceAdminByUserID(gomock.Any(), "user-1").
					Return(&datastore.OrganisationMember{Role: auth.Role{Type: auth.RoleInstanceAdmin}}, nil)
			} else {
				members.EXPECT().FetchInstanceAdminByUserID(gomock.Any(), "user-1").
					Return(nil, datastore.ErrOrgMemberNotFound)
				members.EXPECT().IsSoleOrganisationAdmin(gomock.Any(), "user-1").Return(true, nil)
			}
			opts := &types.APIOptions{OrgMemberRepo: members}
			opts.Cfg.Host = "https://convoy.example.test"
			opts.Cfg.LicenseKey = "synthetic-license"
			opts.Cfg.SSOService.Host = upstream.URL
			opts.Cfg.SSOService.AdminPortalPath = "/synthetic-setup"
			if tc.cloud {
				opts.Cfg.Billing.APIKey = "synthetic-cloud-config"
			}

			req := dataPlaneRequest("/ui/saml/admin-portal", &datastore.User{UID: "user-1"})
			req.Method = http.MethodPost
			req.Body = io.NopCloser(strings.NewReader(`{"return_url":"https://convoy.example.test"}`))
			rec := httptest.NewRecorder()
			(&Handler{A: opts}).GetSSOAdminPortal(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), "https://sso.example.test/setup")
		})
	}
}
