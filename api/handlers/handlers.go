package handlers

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"
	"github.com/subomi/requestmigrations/v2"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/api/policies"
	"github.com/frain-dev/convoy/api/types"
	"github.com/frain-dev/convoy/auth"
	"github.com/frain-dev/convoy/auth/realm/jwt"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/datastore/cached"
	"github.com/frain-dev/convoy/internal/endpoints"
	"github.com/frain-dev/convoy/internal/events"
	"github.com/frain-dev/convoy/internal/filters"
	"github.com/frain-dev/convoy/internal/organisation_members"
	"github.com/frain-dev/convoy/internal/organisations"
	"github.com/frain-dev/convoy/internal/pkg/middleware"
	"github.com/frain-dev/convoy/internal/portal_links"
	"github.com/frain-dev/convoy/internal/projects"
	"github.com/frain-dev/convoy/internal/subscriptions"
	"github.com/frain-dev/convoy/pkg/logger"
	"github.com/frain-dev/convoy/util"
)

type Handler struct {
	A           *types.APIOptions
	Versioning  *requestmigrations.RequestMigration
	loginUserFn func(ctx context.Context, data *models.LoginUser) (*datastore.User, *jwt.Token, error)
}

// orgRepo returns the injected organisation repository, falling back to a freshly
// constructed one when none was wired (e.g. in tests).
func (h *Handler) orgRepo() datastore.OrganisationRepository {
	if h.A.OrgRepo != nil {
		return h.A.OrgRepo
	}
	return organisations.New(h.A.Logger, h.A.DB)
}

// projectRepo returns the injected project repository, falling back to a freshly
// constructed one when none was wired (e.g. in tests). In production wiring
// (ensureAPIRepositories) this is the cached repository, so all project reads
// share the "projects:<id>" cache and all writes invalidate it. Handlers must
// use this accessor instead of constructing their own project repository.
func (h *Handler) projectRepo() datastore.ProjectRepository {
	if h.A.ProjectRepo != nil {
		return h.A.ProjectRepo
	}
	return projects.New(h.A.Logger, h.A.DB)
}

// subscriptionRepo returns the subscription repository handlers must use. When a
// cache is configured it wraps the raw repository in the same decorator the
// dataplane worker reads through, so create, update and delete invalidate
// "subs_by_endpoint:<project>:<endpoint>" instead of leaving the worker to route
// on the pre-change subscription list until the TTL expires. Only the match-path
// lookup is cached; every read the API performs through this repository
// (FindSubscriptionByID, LoadSubscriptionsPaged, CountEndpointSubscriptions) is a
// pass-through, so it cannot serve a stale response to a caller who just wrote.
//
// Invalidation deletes the shared cache entry that the worker reads. Any
// per-replica in-process cache layered in front of it would still serve its own
// copy on the replicas that did not handle the write, so this narrows the
// staleness window rather than closing it fleet-wide.
func (h *Handler) subscriptionRepo() datastore.SubscriptionRepository {
	repo := subscriptions.New(h.A.Logger, h.A.DB)
	if h.A.Cache == nil {
		return repo
	}
	return cached.NewCachedSubscriptionRepository(repo, h.A.Cache, cached.DefaultSubscriptionTTL, h.A.Logger)
}

// filterWriteRepo returns the filter repository filter mutations must go through,
// so create, update and delete invalidate "filters:<subscription>:<eventType>",
// which the worker matches on.
//
// Filter reads deliberately stay on the raw repository.
// FindFilterBySubscriptionAndEventType is read-through cached, not-found included,
// and the API uses it as a uniqueness gate; a stale entry there would reject a
// filter the caller is allowed to create.
func (h *Handler) filterWriteRepo() datastore.FilterRepository {
	repo := filters.New(h.A.Logger, h.A.DB)
	if h.A.Cache == nil {
		return repo
	}
	return cached.NewCachedFilterRepository(repo, h.A.Cache, cached.DefaultFilterTTL, h.A.Logger)
}

// subscriptionSourceKeys returns the source-keyed subscription list keys the
// endpoint's subscriptions currently appear in.
//
// Deleting an endpoint cascade deletes its subscriptions in SQL, inside the
// delete transaction and below the repository, so nothing evicts those lists.
// The source ids exist only on the rows that are about to disappear, so they
// have to be read first. This reads the raw repository because the cached list
// is the thing being invalidated. A failure leaves the lists to the TTL rather
// than blocking the delete.
func (h *Handler) subscriptionSourceKeys(ctx context.Context, projectID, endpointID string) []string {
	if h.A.Cache == nil {
		return nil
	}
	return subscriptionSourceKeys(ctx, h.A.Logger, subscriptions.New(h.A.Logger, h.A.DB), projectID, endpointID)
}

func subscriptionSourceKeys(ctx context.Context, log logger.Logger, repo datastore.SubscriptionRepository, projectID, endpointID string) []string {
	subs, err := repo.FindSubscriptionsByEndpointID(ctx, projectID, endpointID)
	if err != nil {
		log.ErrorContext(ctx, "failed to read subscriptions before endpoint delete, source lists left to expire",
			"error", err, "project_id", projectID, "endpoint_id", endpointID)
		return nil
	}

	seen := make(map[string]struct{}, len(subs))
	keys := make([]string, 0, len(subs))
	for i := range subs {
		sourceID := subs[i].SourceID
		if sourceID == "" {
			continue
		}
		if _, dup := seen[sourceID]; dup {
			continue
		}
		seen[sourceID] = struct{}{}
		keys = append(keys, cached.SubscriptionsBySourceCacheKey(projectID, sourceID))
	}
	return keys
}

// endpointWriteRepo returns the endpoint repository endpoint mutations must go
// through, so create, update, delete, secret expiry and pause or activate
// invalidate "endpoints:<project>:<endpoint>" and
// "endpoints_by_owner:<project>:<owner>", which the delivery path reads. Delete
// also drops the endpoint's subscription list, since that cascade happens in SQL
// below the repository.
//
// This repository never serves a cached read. UpdateEndpointService,
// PauseEndpointService and ActivateEndpointService load the endpoint through it
// and then merge or toggle onto that record, so a worker-populated entry up to
// DefaultEndpointTTL old would become the base of the next write.
func (h *Handler) endpointWriteRepo() datastore.EndpointRepository {
	repo := endpoints.New(h.A.Logger, h.A.DB)
	if h.A.Cache == nil {
		return repo
	}
	return cached.NewInvalidatingEndpointRepository(repo, h.A.Cache, h.A.Logger)
}

// orgMemberRepo returns the injected organisation member repository, falling back to a
// freshly constructed one when none was wired (e.g. in tests).
func (h *Handler) orgMemberRepo() datastore.OrganisationMemberRepository {
	if h.A.OrgMemberRepo != nil {
		return h.A.OrgMemberRepo
	}
	return organisation_members.New(h.A.Logger, h.A.DB)
}

// eventRepo returns the injected event repository, falling back to a freshly
// constructed one when none was wired (e.g. in tests).
func (h *Handler) eventRepo() datastore.EventRepository {
	if h.A.EventRepo != nil {
		return h.A.EventRepo
	}
	return events.New(h.A.Logger, h.A.DB)
}

func (h *Handler) IsReqWithProjectAPIKey(authUser *auth.AuthenticatedUser) bool {
	keyIsAPIKey := authUser.Credential.Type == auth.CredentialTypeAPIKey
	userIsNil := authUser.User == nil

	return keyIsAPIKey && userIsNil
}

func (h *Handler) IsReqWithPersonalAccessToken(authUser *auth.AuthenticatedUser) bool {
	keyIsAPIKey := authUser.Credential.Type == auth.CredentialTypeAPIKey
	userIsNotNil := authUser.User != nil

	return keyIsAPIKey && userIsNotNil
}

func (h *Handler) IsReqWithJWT(authUser *auth.AuthenticatedUser) bool {
	return authUser.Credential.Type == auth.CredentialTypeJWT
}

func (h *Handler) IsReqWithPortalLinkToken(authUser *auth.AuthenticatedUser) bool {
	return authUser.Credential.Type == auth.CredentialTypeToken
}

// rejectPortalLinkToken blocks project-wide reads and mutations that must not
// accept portal credentials (sources CRUD/list, portal-links CRUD/list/refresh,
// broadcast/fanout/dynamic, bulk onboard, OpenAPI import, event types). Portal
// tokens stay on CreateEndpoint / CreateEndpointEvent with ownership checks.
// Failure policy: fail closed 401.
func (h *Handler) rejectPortalLinkToken(w http.ResponseWriter, r *http.Request) bool {
	authUser := middleware.GetAuthUserFromContext(r.Context())
	if authUser == nil || !h.IsReqWithPortalLinkToken(authUser) {
		return false
	}
	_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
	return true
}

// requireJWTProjectManage enforces PermissionProjectManage for JWT and PAT
// callers on endpoint mutations. Portal tokens keep CanManageEndpoint /
// ownership checks; project API keys stay project-scoped and are skipped.
// Failure policy: fail closed with 403 when Authorize rejects.
func (h *Handler) requireJWTProjectManage(w http.ResponseWriter, r *http.Request, project *datastore.Project) bool {
	authUser := middleware.GetAuthUserFromContext(r.Context())
	if authUser == nil {
		return true
	}
	if !h.IsReqWithJWT(authUser) && !h.IsReqWithPersonalAccessToken(authUser) {
		return true
	}
	if err := h.A.Authz.Authorize(r.Context(), string(policies.PermissionProjectManage), project); err != nil {
		_ = render.Render(w, r, util.NewErrorResponse("Unauthorized", http.StatusForbidden))
		return false
	}
	return true
}

// canViewProjectCredentials keeps stored credentials available to existing
// editors, but not to callers with read-only access.
func (h *Handler) canViewProjectCredentials(r *http.Request, project *datastore.Project) bool {
	authUser := middleware.GetAuthUserFromContext(r.Context())
	if authUser == nil {
		return false
	}
	switch {
	case h.IsReqWithPortalLinkToken(authUser):
		link, err := h.retrievePortalLinkFromToken(r)
		return err == nil && link != nil && link.CanManageEndpoint
	case h.IsReqWithProjectAPIKey(authUser):
		key, ok := authUser.APIKey.(*datastore.APIKey)
		return ok && key != nil && key.Role.Type != auth.RoleProjectViewer
	case h.IsReqWithJWT(authUser), h.IsReqWithPersonalAccessToken(authUser):
		return h.A.Authz.Authorize(r.Context(), string(policies.PermissionProjectManage), project) == nil
	default:
		return authUser.AuthenticatedByRealm == auth.FileRealmName && authUser.Role.Type == auth.RoleInstanceAdmin
	}
}

// canViewRawHeaders reports whether the caller may see unredacted request and
// response headers on event deliveries and delivery attempts. Portal-link
// holders are external, weakest-trust callers, so their headers stay redacted;
// API-key and authenticated dashboard (JWT) callers see the real values.
// Fails closed: an unknown/nil caller gets redacted headers.
func (h *Handler) canViewRawHeaders(authUser *auth.AuthenticatedUser) bool {
	if authUser == nil {
		return false
	}
	return !h.IsReqWithPortalLinkToken(authUser)
}

func (h *Handler) retrieveProject(r *http.Request) (*datastore.Project, error) {
	authUser := middleware.GetAuthUserFromContext(r.Context())

	var project *datastore.Project
	var err error

	projectRepo := h.projectRepo()

	switch {
	case h.IsReqWithJWT(authUser), h.IsReqWithPersonalAccessToken(authUser):
		projectID := chi.URLParam(r, "projectID")
		if util.IsStringEmpty(projectID) {
			return nil, errors.New("project id not present in request")
		}

		project, err = projectRepo.FetchProjectByID(r.Context(), projectID)
		if err != nil {
			return nil, err
		}

		if err := h.A.Authz.Authorize(r.Context(), string(policies.PermissionProjectView), project); err != nil {
			return nil, err
		}
	case h.IsReqWithProjectAPIKey(authUser):
		apiKey, ok := authUser.APIKey.(*datastore.APIKey)
		if !ok {
			return nil, errors.New("invalid auth object")
		}

		projectID := apiKey.Role.Project

		project, err = projectRepo.FetchProjectByID(r.Context(), projectID)
		if err != nil {
			return nil, err
		}
	case authUser.AuthenticatedByRealm == auth.FileRealmName && authUser.Role.Type == auth.RoleInstanceAdmin:
		projectID := chi.URLParam(r, "projectID")
		if util.IsStringEmpty(projectID) {
			return nil, errors.New("project id not present in request")
		}

		project, err = projectRepo.FetchProjectByID(r.Context(), projectID)
		if err != nil {
			return nil, err
		}
	case h.IsReqWithPortalLinkToken(authUser):
		if len(authUser.Credential.Token) > 0 { // this is the legacy static token type
			svc := portal_links.New(h.A.Logger, h.A.DB)
			pLink, err2 := svc.GetPortalLinkByToken(r.Context(), authUser.Credential.Token)
			if err2 != nil {
				return nil, err2
			}

			project, err2 = projectRepo.FetchProjectByID(r.Context(), pLink.ProjectID)
			if err2 != nil {
				return nil, err2
			}
		} else {
			portalLink, ok := authUser.PortalLink.(*datastore.PortalLink)
			if !ok {
				return nil, errors.New("invalid auth object")
			}

			projectID := portalLink.ProjectID
			project, err = projectRepo.FetchProjectByID(r.Context(), projectID)
			if err != nil {
				return nil, err
			}

			return project, nil
		}

	default: // No auth, this is an impossible scenario, but fail anyways.
		return nil, errors.New("auth: auth object was not recognized")
	}

	return project, nil
}

// getProjectFromContext retrieves the project from context if available,
// otherwise falls back to retrieveProject(). This avoids redundant database
// queries when middleware has already loaded the project.
func (h *Handler) getProjectFromContext(r *http.Request) (*datastore.Project, error) {
	// First check if project is already in context (set by RequireEnabledProject middleware)
	if cachedProject := r.Context().Value(convoy.ProjectCtx); cachedProject != nil {
		return cachedProject.(*datastore.Project), nil
	}

	// Fall back to retrieveProject for cases without middleware
	return h.retrieveProject(r)
}

func (h *Handler) retrieveHost() (string, error) {
	cfg, err := config.Get()
	if err != nil {
		return "", err
	}

	return cfg.Host, nil
}

func (h *Handler) retrieveOrganisation(r *http.Request) (*datastore.Organisation, error) {
	var (
		org *datastore.Organisation
		err error
	)

	orgID := chi.URLParam(r, "orgID")
	if util.IsStringEmpty(orgID) {
		orgID = r.URL.Query().Get("orgID")
	}
	if util.IsStringEmpty(orgID) {
		orgID = strings.TrimSpace(r.Header.Get(headerOrganisationID))
	}
	if !util.IsStringEmpty(orgID) {
		orgRepo := organisations.New(h.A.Logger, h.A.DB)
		org, err = orgRepo.FetchOrganisationByID(r.Context(), orgID)
		if err == nil && org != nil {
			return org, nil
		}
	}

	if cachedOrg := r.Context().Value(convoy.OrganisationCtx); cachedOrg != nil {
		org = cachedOrg.(*datastore.Organisation)
	} else if cachedProject := r.Context().Value(convoy.ProjectCtx); cachedProject != nil {
		project := cachedProject.(*datastore.Project)
		orgRepo := organisations.New(h.A.Logger, h.A.DB)
		org, err = orgRepo.FetchOrganisationByID(r.Context(), project.OrganisationID)
	} else if projectID := chi.URLParam(r, "projectID"); projectID != "" {
		projectRepo := h.projectRepo()
		var project *datastore.Project
		project, err = projectRepo.FetchProjectByID(r.Context(), projectID)
		if err == nil {
			orgRepo := organisations.New(h.A.Logger, h.A.DB)
			org, err = orgRepo.FetchOrganisationByID(r.Context(), project.OrganisationID)
		}
	}

	if err != nil || org == nil {
		return nil, err
	}

	return org, nil
}

func (h *Handler) retrieveMembership(r *http.Request) (*datastore.OrganisationMember, error) {
	org, err := h.retrieveOrganisation(r)
	if err != nil {
		return &datastore.OrganisationMember{}, err
	}

	user, err := h.retrieveUser(r)
	if err != nil {
		return &datastore.OrganisationMember{}, err
	}

	orgMemberRepo := organisation_members.New(h.A.Logger, h.A.DB)
	return orgMemberRepo.FetchOrganisationMemberByUserID(r.Context(), user.UID, org.UID)
}

func (h *Handler) retrieveUser(r *http.Request) (*datastore.User, error) {
	// Comma-ok on the context value directly (middleware.GetAuthUserFromContext does an
	// unchecked assertion that panics on unauthenticated routes). Callers that need a user
	// already handle this error; the license display path relies on it to fail open (no
	// user => orgCount stays -1, never gated) on portal/no-user routes.
	authUser, ok := r.Context().Value(convoy.AuthUserCtx).(*auth.AuthenticatedUser)
	if !ok || authUser == nil {
		return &datastore.User{}, errors.New("user not found")
	}
	user, ok := authUser.User.(*datastore.User)
	if !ok {
		return &datastore.User{}, errors.New("user not found")
	}

	return user, nil
}

func (h *Handler) retrievePortalLinkFromToken(r *http.Request) (*datastore.PortalLink, error) {
	var pLink *datastore.PortalLink
	var err error

	authUser := middleware.GetAuthUserFromContext(r.Context())
	if len(authUser.Credential.Token) > 0 { // this is the legacy static token type
		svc := portal_links.New(h.A.Logger, h.A.DB)
		pLink, err = svc.GetPortalLinkByToken(r.Context(), authUser.Credential.Token)
		if err != nil {
			return nil, err
		}
	} else {
		portalLink, ok := authUser.PortalLink.(*datastore.PortalLink)
		if !ok {
			return nil, errors.New("invalid auth object")
		}

		return portalLink, nil
	}

	return pLink, nil
}

// portalLinkOwnedEndpointIDs resolves the endpoint ids owned by the portal link behind
// the current request. The isPortal return reports whether the request actually uses a
// portal-link token; for non-portal requests (JWT / API key / dashboard) it is false and
// the caller must skip owner scoping. On a resolution error it writes the error response
// and returns ok=false; callers must stop processing in that case.
func (h *Handler) portalLinkOwnedEndpointIDs(w http.ResponseWriter, r *http.Request, authUser *auth.AuthenticatedUser) (ownedIDs []string, isPortal, ok bool) {
	if !h.IsReqWithPortalLinkToken(authUser) {
		return nil, false, true
	}

	portalLink, err := h.retrievePortalLinkFromToken(r)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return nil, true, false
	}

	ownedIDs, err = h.getEndpoints(r, portalLink)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return nil, true, false
	}

	return ownedIDs, true, true
}

// ensurePortalLinkOwnsEndpoints enforces portal-link owner scoping for by-id and
// sub-resource handlers reachable on /portal-api. For a portal-link request EVERY
// supplied endpoint id must belong to the portal link's owner; for non-portal requests
// it is a no-op so admin / API access is unchanged. It writes the error response and
// returns false when the request must be stopped.
//
// Failure policy: fail closed. An empty id list, an empty id, or any id not owned by the
// caller is rejected with 401. Use this for resources tied to exactly one endpoint
// (endpoints, subscriptions, event deliveries, filters) and for batch operations where
// every targeted resource must belong to the caller.
func (h *Handler) ensurePortalLinkOwnsEndpoints(w http.ResponseWriter, r *http.Request, authUser *auth.AuthenticatedUser, endpointIDs ...string) bool {
	ownedIDs, isPortal, ok := h.portalLinkOwnedEndpointIDs(w, r, authUser)
	if !ok {
		return false
	}
	if !isPortal {
		return true
	}

	if len(endpointIDs) == 0 {
		_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
		return false
	}

	for _, endpointID := range endpointIDs {
		if util.IsStringEmpty(endpointID) || !util.StringSliceContains(ownedIDs, endpointID) {
			_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
			return false
		}
	}

	return true
}

// ensurePortalLinkOwnsAnyEndpoint enforces portal-link owner scoping for resources that
// can be associated with several endpoints (events). For a portal-link request AT LEAST
// ONE supplied endpoint id must be owned by the portal link, mirroring the list handlers
// which surface an event when any of its endpoints is owned by the caller. No-op for
// non-portal requests.
//
// Failure policy: fail closed. If none of the ids are owned (or the list is empty) the
// request is rejected with 401.
func (h *Handler) ensurePortalLinkOwnsAnyEndpoint(w http.ResponseWriter, r *http.Request, authUser *auth.AuthenticatedUser, endpointIDs ...string) bool {
	ownedIDs, isPortal, ok := h.portalLinkOwnedEndpointIDs(w, r, authUser)
	if !ok {
		return false
	}
	if !isPortal {
		return true
	}

	for _, endpointID := range endpointIDs {
		if !util.IsStringEmpty(endpointID) && util.StringSliceContains(ownedIDs, endpointID) {
			return true
		}
	}

	_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
	return false
}

// requirePortalLinkOwnsSubscription is route middleware that, for portal-link requests,
// verifies the {subscriptionID} in the path belongs to an endpoint owned by the portal
// link before the wrapped (filter) handlers run. It centralizes owner scoping for the
// filter sub-resource so every current and future filter route shares one check. No-op
// for non-portal (JWT / API key) requests. Fail closed: a missing or foreign
// subscription is rejected before the handler runs.
func (h *Handler) RequirePortalLinkOwnsSubscription() func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authUser := middleware.GetAuthUserFromContext(r.Context())
			if h.IsReqWithPortalLinkToken(authUser) {
				project, err := h.retrieveProject(r)
				if err != nil {
					_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
					return
				}

				sub, err := h.subscriptionRepo().FindSubscriptionByID(r.Context(), project.UID, chi.URLParam(r, "subscriptionID"))
				if err != nil {
					if errors.Is(err, datastore.ErrSubscriptionNotFound) {
						_ = render.Render(w, r, util.NewErrorResponse("failed to find subscription", http.StatusNotFound))
						return
					}
					_ = render.Render(w, r, util.NewServiceErrResponse(err))
					return
				}

				if !h.ensurePortalLinkOwnsEndpoints(w, r, authUser, sub.EndpointID) {
					return
				}
			}

			next.ServeHTTP(w, r)
		})
	}
}

func (h *Handler) portalEndpointManager(w http.ResponseWriter, r *http.Request) (*datastore.PortalLink, bool) {
	portalLink, err := h.retrievePortalLinkFromToken(r)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return nil, false
	}
	if !portalLink.CanManageEndpoint {
		_ = render.Render(w, r, util.NewErrorResponse("Unauthorized", http.StatusForbidden))
		return nil, false
	}
	return portalLink, true
}

func (h *Handler) CanManageEndpoint() func(next http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := h.portalEndpointManager(w, r); ok {
				next.ServeHTTP(w, r)
			}
		})
	}
}

func (h *Handler) isOrganisationDisabled(org *datastore.Organisation) bool {
	return org.DisabledAt.Valid && org.DisabledAt.Time.After(time.Unix(0, 0))
}
