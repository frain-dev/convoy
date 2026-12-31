package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jaswdr/faker"
	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/api/testdb"
	"github.com/frain-dev/convoy/auth"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/database"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/datastore/cached"
	"github.com/frain-dev/convoy/internal/api_keys"
	"github.com/frain-dev/convoy/internal/endpoints"
	"github.com/frain-dev/convoy/internal/pkg/fflag"
	"github.com/frain-dev/convoy/internal/pkg/license"
	"github.com/frain-dev/convoy/internal/pkg/metrics"
	"github.com/frain-dev/convoy/internal/pkg/middleware"
	"github.com/frain-dev/convoy/internal/portal_links"
	"github.com/frain-dev/convoy/internal/projects"
	"github.com/frain-dev/convoy/internal/sources"
	"github.com/frain-dev/convoy/internal/subscriptions"
	"github.com/frain-dev/convoy/internal/users"
	log "github.com/frain-dev/convoy/pkg/logger"
	"github.com/frain-dev/convoy/pkg/msgpack"
	convoyqueue "github.com/frain-dev/convoy/queue"
	"github.com/frain-dev/convoy/worker/task"
)

type PublicEndpointIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultOrg     *datastore.Organisation
	DefaultProject *datastore.Project
	DefaultUser    *datastore.User
	APIKey         string
	PersonalAPIKey string
}

func (s *PublicEndpointIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicEndpointIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)
	s.DefaultUser = user

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)
	s.DefaultOrg = org

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, s.DefaultOrg.UID)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, err = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")
	require.NoError(s.T(), err)

	_, s.PersonalAPIKey, err = testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test-personal-key", string(datastore.PersonalKey), s.DefaultUser.UID)
	require.NoError(s.T(), err)

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicEndpointIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetEndpoint_EndpointNotFound() {
	appID := "123"
	expectedStatusCode := http.StatusNotFound

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, appID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetProjects_ProjectAPIKey_CrossOrg_Forbidden() {
	otherOwner, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)

	otherOrg, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, otherOwner)
	require.NoError(s.T(), err)

	_, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, otherOrg.UID)
	require.NoError(s.T(), err)

	// A project API key scoped to DefaultProject must not list another org's
	// projects by passing its orgID.
	url := fmt.Sprintf("/api/v1/projects?orgID=%s", otherOrg.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusForbidden, w.Code)
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetProjects_ProjectAPIKey_OwnOrg_Authorized() {
	url := fmt.Sprintf("/api/v1/projects?orgID=%s", s.DefaultOrg.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusOK, w.Code)
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetProjects_PersonalAPIKey_NonMember_Forbidden() {
	otherOwner, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)

	otherOrg, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, otherOwner)
	require.NoError(s.T(), err)

	// The personal key belongs to DefaultUser, who is not a member of otherOrg.
	url := fmt.Sprintf("/api/v1/projects?orgID=%s", otherOrg.UID)
	req := createRequest(http.MethodGet, url, s.PersonalAPIKey, nil)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusForbidden, w.Code)
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetEndpoint_ValidEndpoint() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpoint.UID, dbEndpoint.UID)
	require.Equal(s.T(), endpoint.Name, dbEndpoint.Name)
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetEndpoint_ValidEndpoint_WithPersonalAPIKey() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	req := createRequest(http.MethodGet, url, s.PersonalAPIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpoint.UID, dbEndpoint.UID)
	require.Equal(s.T(), endpoint.Name, dbEndpoint.Name)
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetEndpoints_ValidEndpoints() {
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	totalEndpoints := r.Intn(5) + 1
	expectedStatusCode := http.StatusOK

	// Just Before.
	err := testdb.SeedMultipleEndpoints(s.ConvoyApp.A.DB, s.DefaultProject, totalEndpoints)
	require.NoError(s.T(), err)

	// Arrange.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp pagedResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), totalEndpoints, len(resp.Content.([]interface{})))
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetEndpoints_ValidEndpoints_WithPersonalAPIKey() {
	r := rand.New(rand.NewSource(time.Now().UnixNano()))
	totalEndpoints := r.Intn(5) + 1
	expectedStatusCode := http.StatusOK

	// Just Before.
	_ = testdb.SeedMultipleEndpoints(s.ConvoyApp.A.DB, s.DefaultProject, totalEndpoints)

	// Arrange.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.PersonalAPIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp pagedResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), totalEndpoints, len(resp.Content.([]interface{})))
}

func (s *PublicEndpointIntegrationTestSuite) Test_GetEndpoints_Filters() {
	s.T().Skip("Depends on #637")
}

func (s *PublicEndpointIntegrationTestSuite) Test_CreateEndpoint() {
	endpointTitle := fmt.Sprintf("Test-%s", ulid.Make().String())
	endpointURL := "https://google.com"
	expectedStatusCode := http.StatusCreated

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"name": "%s",
		"description": "test endpoint",
		"url": "%s"
	}`, endpointTitle, endpointURL)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpoint.UID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpointTitle, dbEndpoint.Name)
	require.Equal(s.T(), endpointURL, dbEndpoint.Url)
	require.Equal(s.T(), "application/json", dbEndpoint.ContentType) // Default content type should be JSON
}

func (s *PublicEndpointIntegrationTestSuite) Test_CreateEndpointWithPersonalAPIKey() {
	endpointTitle := fmt.Sprintf("Test-%s", ulid.Make().String())
	endpointURL := "https://www.google.com/webhp"
	expectedStatusCode := http.StatusCreated

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", s.DefaultProject.UID)
	body := serialize(`{
		"name": "%s",
		"description": "test endpoint",
		"url": "%s"
		}`, endpointTitle, endpointURL)
	req := createRequest(http.MethodPost, url, s.PersonalAPIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbApp, err := endpointRepo.FindEndpointByID(context.Background(), endpoint.UID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpointTitle, dbApp.Name)
	require.Equal(s.T(), endpointURL, dbApp.Url)
}

func (s *PublicEndpointIntegrationTestSuite) Test_CreateEndpointWithFormContentType() {
	endpointTitle := fmt.Sprintf("Test-Form-%s", ulid.Make().String())
	endpointURL := "http://example.com"
	expectedStatusCode := http.StatusCreated

	// Create a project that allows HTTP endpoints
	cfg := datastore.DefaultProjectConfig
	cfg.SSL = &datastore.SSLConfiguration{EnforceSecureEndpoints: false}
	project, err := testdb.SeedProject(s.ConvoyApp.A.DB, "", "testing", s.DefaultOrg.UID, datastore.OutgoingProject, &cfg)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: project.UID,
	}

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")
	require.NoError(s.T(), err)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", project.UID)
	plainBody := fmt.Sprintf(`{
		"name": "%s",
		"description": "test endpoint with form content type",
		"url": "%s",
		"content_type": "application/x-www-form-urlencoded"
	}`, endpointTitle, endpointURL)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, key, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	if w.Code != expectedStatusCode {
		s.T().Logf("Expected status %d, got %d. Response body: %s", expectedStatusCode, w.Code, w.Body.String())
	}
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpoint.UID, project.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpointTitle, dbEndpoint.Name)
	require.Equal(s.T(), endpointURL, dbEndpoint.Url)
	require.Equal(s.T(), "application/x-www-form-urlencoded", dbEndpoint.ContentType)
}

func (s *PublicEndpointIntegrationTestSuite) Test_CreateEndpoint_NoName() {
	endpointTitle := ""
	expectedStatusCode := http.StatusBadRequest

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"name": "%s"
	}`, endpointTitle)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEndpointIntegrationTestSuite) Test_UpdateEndpoint_InvalidRequest() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusBadRequest

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	plainBody := ""
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEndpointIntegrationTestSuite) Test_UpdateEndpoint() {
	title := "random-name"
	endpointURL := "https://www.google.com/webhp"
	supportEmail := "10xengineer@getconvoy.io"
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusAccepted

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	plainBody := fmt.Sprintf(`{
		"name": "%s",
		"description": "test endpoint",
		"url": "%s",
		"support_email": "%s"
 	}`, title, endpointURL, supportEmail)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpoint.UID, dbEndpoint.UID)
	require.Equal(s.T(), title, dbEndpoint.Name)
	require.Equal(s.T(), supportEmail, dbEndpoint.SupportEmail)
	require.Equal(s.T(), endpointURL, dbEndpoint.Url)
	require.Equal(s.T(), "application/json", dbEndpoint.ContentType) // Default content type should be JSON
}

func (s *PublicEndpointIntegrationTestSuite) Test_UpdateEndpointWithFormContentType() {
	title := "random-form-endpoint"
	endpointURL := "https://www.google.com/webhp"
	supportEmail := "10xengineer@getconvoy.io"
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusAccepted

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	plainBody := fmt.Sprintf(`{
		"name": "%s",
		"description": "test endpoint with form content type",
		"url": "%s",
		"support_email": "%s",
		"content_type": "application/x-www-form-urlencoded"
 	}`, title, endpointURL, supportEmail)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpoint.UID, dbEndpoint.UID)
	require.Equal(s.T(), title, dbEndpoint.Name)
	require.Equal(s.T(), supportEmail, dbEndpoint.SupportEmail)
	require.Equal(s.T(), endpointURL, dbEndpoint.Url)
	require.Equal(s.T(), "application/x-www-form-urlencoded", dbEndpoint.ContentType)
}

func (s *PublicEndpointIntegrationTestSuite) Test_UpdateEndpoint_WithPersonalAPIKey() {
	title := "random-name"
	supportEmail := "10xengineer@getconvoy.io"
	isDisabled := randBool()
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusAccepted
	endpointURL := "https://www.google.com/webhp"

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", isDisabled, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	body := serialize(`{
		"name": "%s",
		"description": "test endpoint",
		"support_email": "%s",
		"url": "%s",
		"is_disabled": %t
	}`, title, supportEmail, endpointURL, !isDisabled)
	req := createRequest(http.MethodPut, url, s.PersonalAPIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpoint.UID, dbEndpoint.UID)
	require.Equal(s.T(), title, dbEndpoint.Name)
	require.Equal(s.T(), supportEmail, dbEndpoint.SupportEmail)
	require.Equal(s.T(), endpointURL, dbEndpoint.Url)
}

func (s *PublicEndpointIntegrationTestSuite) Test_DeleteEndpoint() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	req := createRequest(http.MethodDelete, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	_, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.Error(s.T(), err, datastore.ErrEndpointNotFound)
}

func (s *PublicEndpointIntegrationTestSuite) Test_DeleteEndpoint_WithPersonalAPIKey() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s", s.DefaultProject.UID, endpointID)
	req := createRequest(http.MethodDelete, url, s.PersonalAPIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	_, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.Error(s.T(), err, datastore.ErrEndpointNotFound)
}

func (s *PublicEndpointIntegrationTestSuite) Test_CreateEndpoint_AllowHTTP() {
	title := "random-name"
	f := faker.New()
	endpointURL := "http://cgc.info/povn-awjx.html"
	secret := f.Lorem().Text(25)
	expectedStatusCode := http.StatusCreated

	cfg := datastore.DefaultProjectConfig
	cfg.SSL = &datastore.SSLConfiguration{EnforceSecureEndpoints: false}
	project, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "test"+ulid.Make().String(), s.DefaultOrg.UID, datastore.OutgoingProject, &cfg)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: project.UID,
	}

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", project.UID)
	plainBody := fmt.Sprintf(`{
		"name": "%s",
		"url": "%s",
		"secret": "%s",
		"description": "default endpoint",
		"authentication": {
			"type": "api_key",
			"api_key": {
				"header_name": "x-api-key",
				"header_value": "testapikey"
			}
		}
	}`, title, endpointURL, secret)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, key, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	require.Equal(s.T(), title, endpoint.Name)
	require.Equal(s.T(), endpointURL, endpoint.Url)
	require.Equal(s.T(), datastore.EndpointAuthenticationType("api_key"), endpoint.Authentication.Type)
	require.Equal(s.T(), "x-api-key", endpoint.Authentication.ApiKey.HeaderName)
	require.Equal(s.T(), "testapikey", endpoint.Authentication.ApiKey.HeaderValue)
}

func (s *PublicEndpointIntegrationTestSuite) Test_CreateEndpoint_With_Custom_Authentication() {
	title := "random-name"
	f := faker.New()
	endpointURL := "https://www.google.com/webhp"
	secret := f.Lorem().Text(25)
	expectedStatusCode := http.StatusCreated

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"name": "%s",
		"url": "%s",
		"secret": "%s",
		"description": "default endpoint",
		"authentication": {
			"type": "api_key",
			"api_key": {
				"header_name": "x-api-key",
				"header_value": "testapikey"
			}
		}
	}`, title, endpointURL, secret)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	require.Equal(s.T(), title, endpoint.Name)
	require.Equal(s.T(), endpointURL, endpoint.Url)
	require.Equal(s.T(), datastore.EndpointAuthenticationType("api_key"), endpoint.Authentication.Type)
	require.Equal(s.T(), "x-api-key", endpoint.Authentication.ApiKey.HeaderName)
	require.Equal(s.T(), "testapikey", endpoint.Authentication.ApiKey.HeaderValue)
}

func (s *PublicEndpointIntegrationTestSuite) Test_TestOAuth2Connection_BlocksInternalTokenURLByDefault() {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("metadata secret"))
	}))
	defer server.Close()

	body := serialize(`{
		"oauth2": {
			"url": "%s",
			"client_id": "client-id",
			"client_secret": "client-secret",
			"authentication_type": "shared_secret"
		}
	}`, server.URL)
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/oauth2/test", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusOK, w.Code)
	require.Equal(s.T(), 0, hits)

	var resp models.TestOAuth2Response
	parseResponse(s.T(), w.Result(), &resp)
	require.False(s.T(), resp.Success)
	require.Empty(s.T(), resp.AccessToken)
	require.NotContains(s.T(), resp.Error, "metadata secret")
}

func (s *PublicEndpointIntegrationTestSuite) Test_TestOAuth2Connection_BlocksInternalTokenURL() {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte("metadata secret"))
	}))
	defer server.Close()

	originalLicenser := s.ConvoyApp.A.Licenser
	originalFFlag := s.ConvoyApp.A.FFlag
	s.ConvoyApp.A.Licenser = ipRulesEnabledLicenser{Licenser: originalLicenser}
	s.ConvoyApp.A.FFlag = fflag.NewFFlag([]string{string(fflag.IpRules)})
	defer func() {
		s.ConvoyApp.A.Licenser = originalLicenser
		s.ConvoyApp.A.FFlag = originalFFlag
	}()

	body := serialize(`{
		"oauth2": {
			"url": "%s",
			"client_id": "client-id",
			"client_secret": "client-secret",
			"authentication_type": "shared_secret"
		}
	}`, server.URL)
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/oauth2/test", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusOK, w.Code)
	require.Equal(s.T(), 0, hits)

	var resp models.TestOAuth2Response
	parseResponse(s.T(), w.Result(), &resp)
	require.False(s.T(), resp.Success)
	require.NotContains(s.T(), resp.Error, "metadata secret")
}

func (s *PublicEndpointIntegrationTestSuite) Test_ExpireEndpointSecret() {
	endpointID := ulid.Make().String()
	f := faker.New()
	secret := f.Lorem().Text(25)
	expiration := 7
	expectedStatusCode := http.StatusOK

	// Just Before.
	e, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)
	_, _ = testdb.SeedEndpointSecret(s.ConvoyApp.A.DB, e, secret)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s/expire_secret", s.DefaultProject.UID, endpointID)
	plainBody := fmt.Sprintf(`{
		"expiration": %d
	}`, expiration)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var endpoint datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint2, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.NotEmpty(s.T(), endpoint2.Secrets[0].ExpiresAt)
}

func (s *PublicEndpointIntegrationTestSuite) Test_PauseEndpoint_PausedStatus() {
	endpointId := ulid.Make().String()

	// Just Before
	_, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointId, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s/pause", s.DefaultProject.UID, endpointId)
	req := createRequest(http.MethodPut, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusAccepted, w.Code)

	// Deep Asset
	var endpoint *datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointId, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpointId, dbEndpoint.UID)
	require.Equal(s.T(), datastore.PausedEndpointStatus, dbEndpoint.Status)
}

func (s *PublicEndpointIntegrationTestSuite) Test_PauseEndpoint_ActiveStatus() {
	endpointId := ulid.Make().String()

	// Just Before
	_, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointId, "", "", false, datastore.PausedEndpointStatus)
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/endpoints/%s/pause", s.DefaultProject.UID, endpointId)
	req := createRequest(http.MethodPut, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusAccepted, w.Code)

	// Deep Asset
	var endpoint *datastore.Endpoint
	parseResponse(s.T(), w.Result(), &endpoint)

	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointId, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), endpointId, dbEndpoint.UID)
	require.Equal(s.T(), datastore.ActiveEndpointStatus, dbEndpoint.Status)
}

func TestPublicEndpointIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicEndpointIntegrationTestSuite))
}

type PublicEventIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultProject *datastore.Project
	APIKey         string
}

type recordingQueuer struct {
	jobs []*convoyqueue.Job
	opts convoyqueue.QueueOptions
}

func (q *recordingQueuer) Write(_ context.Context, _ convoy.TaskName, _ convoy.QueueName, job *convoyqueue.Job) error {
	q.jobs = append(q.jobs, job)
	return nil
}

func (q *recordingQueuer) WriteWithoutTimeout(ctx context.Context, taskName convoy.TaskName, queueName convoy.QueueName, job *convoyqueue.Job) error {
	return q.Write(ctx, taskName, queueName, job)
}

func (q *recordingQueuer) Options() convoyqueue.QueueOptions {
	return q.opts
}

type failingQueuer struct {
	convoyqueue.Queuer
}

func (q failingQueuer) Write(context.Context, convoy.TaskName, convoy.QueueName, *convoyqueue.Job) error {
	return errors.New("queue unreachable")
}

type transformationsDisabledLicenser struct {
	license.Licenser
}

func (l transformationsDisabledLicenser) Transformations() bool {
	return false
}

type ipRulesEnabledLicenser struct {
	license.Licenser
}

func (l ipRulesEnabledLicenser) IpRules() bool {
	return true
}

type projectDisabledLicenser struct {
	license.Licenser
	disabledProjectID string
}

func (l projectDisabledLicenser) ProjectEnabled(projectID string) bool {
	return projectID != l.disabledProjectID
}

func (s *PublicEventIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicEventIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)

	// Setup Default Project.
	s.DefaultProject, _ = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, org.UID)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, _ = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicEventIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
	requireQueuedEventUID(s.T(), w, "*", "")
}

// The event creation path must be charged to the ingest bucket and nothing else.
// While it also sat under the projects router's limiter, every event write spent
// a token of the API bucket too, so api_rate_limit capped the primary event
// intake and its fail closed policy governed the path.
func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_ChargesIngestBucketOnly() {
	rate := &recordingRateLimiter{}
	originalRate := s.ConvoyApp.A.Rate
	s.ConvoyApp.A.Rate = rate
	defer func() { s.ConvoyApp.A.Rate = originalRate }()

	endpointID := ulid.Make().String()
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusCreated, w.Code)
	require.Equal(s.T(), []string{middleware.RateLimitBucketIngest}, rate.charged())
}

// The whole point of the ingest policy. With the limiter backend down, the event
// still lands, after traversing every middleware the real router puts on this
// path. A single fail closed limiter anywhere on the path returns 429 here.
func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_LimiterBackendFailureFailsOpen() {
	originalRate := s.ConvoyApp.A.Rate
	s.ConvoyApp.A.Rate = failingRateLimiter{}
	defer func() { s.ConvoyApp.A.Rate = originalRate }()

	endpointID := ulid.Make().String()
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusCreated, w.Code)
}

// Fail open covers backend failures only. A genuine limit hit still rejects, so
// the ingest surface is rate limited, not exempt.
func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_GenuineLimitHitIsRejected() {
	originalRate := s.ConvoyApp.A.Rate
	s.ConvoyApp.A.Rate = rejectingRateLimiter{}
	defer func() { s.ConvoyApp.A.Rate = originalRate }()

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, ulid.Make().String())

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusTooManyRequests, w.Code)
	require.Equal(s.T(), "1", w.Header().Get("Retry-After"))
}

// The API surface keeps the opposite policy. Reading events costs the caller a
// retry, not an event, so a limiter backend failure still rejects here.
func (s *PublicEventIntegrationTestSuite) Test_GetEventsPaged_LimiterBackendFailureFailsClosed() {
	originalRate := s.ConvoyApp.A.Rate
	s.ConvoyApp.A.Rate = failingRateLimiter{}
	defer func() { s.ConvoyApp.A.Rate = originalRate }()

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusTooManyRequests, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_RejectsMissingDeliveryTarget() {
	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"event_type":"*", "data":{"level":"test"}}`)

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
	require.Contains(s.T(), w.Body.String(), "please provide an endpoint ID")
	require.Empty(s.T(), recorder.jobs)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_RejectsAppIDWithNoEndpoints() {
	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"app_id":"%s", "event_type":"*", "data":{"level":"test"}}`, ulid.Make().String())

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
	require.Contains(s.T(), w.Body.String(), "app ID has no configured endpoints")
	require.Empty(s.T(), recorder.jobs)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_QueueWriteFails() {
	endpointID := ulid.Make().String()
	_, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	originalQueue := s.ConvoyApp.A.Queue
	s.ConvoyApp.A.Queue = failingQueuer{originalQueue}
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)
	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusInternalServerError, w.Code)
	require.Contains(s.T(), w.Body.String(), "failed to queue event")
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_UsesAPIKeyProjectWhenURLProjectDiffers() {
	otherProject, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "url-project-"+ulid.Make().String(), s.DefaultProject.OrganisationID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	endpointID := ulid.Make().String()
	_, err = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)
	url := fmt.Sprintf("/api/v1/projects/%s/events", otherProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusCreated, w.Code)
	require.Len(s.T(), recorder.jobs, 1)

	var queuedEvent task.CreateEvent
	err = msgpack.DecodeMsgPack(recorder.jobs[0].Payload, &queuedEvent)
	require.NoError(s.T(), err)
	require.Equal(s.T(), s.DefaultProject.UID, queuedEvent.Params.ProjectID)
	require.NotEqual(s.T(), otherProject.UID, queuedEvent.Params.ProjectID)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_RejectsEndpointFromURLProject() {
	otherProject, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "url-project-"+ulid.Make().String(), s.DefaultProject.OrganisationID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	endpointID := ulid.Make().String()
	_, err = testdb.SeedEndpoint(s.ConvoyApp.A.DB, otherProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)
	url := fmt.Sprintf("/api/v1/projects/%s/events", otherProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
	require.Empty(s.T(), recorder.jobs)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_RejectsDisabledAPIKeyProjectWhenURLProjectDiffers() {
	otherProject, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "url-project-"+ulid.Make().String(), s.DefaultProject.OrganisationID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	endpointID := ulid.Make().String()
	_, err = testdb.SeedEndpoint(s.ConvoyApp.A.DB, otherProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	originalLicenser := s.ConvoyApp.A.Licenser
	s.ConvoyApp.A.Licenser = projectDisabledLicenser{Licenser: originalLicenser, disabledProjectID: s.DefaultProject.UID}
	defer func() { s.ConvoyApp.A.Licenser = originalLicenser }()

	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)
	url := fmt.Sprintf("/api/v1/projects/%s/events", otherProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
	require.Empty(s.T(), recorder.jobs)
}

func (s *PublicEventIntegrationTestSuite) Test_DataPlaneCreateEndpointEvent_RejectsDisabledAPIKeyProject() {
	otherProject, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "url-project-"+ulid.Make().String(), s.DefaultProject.OrganisationID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	originalLicenser := s.ConvoyApp.A.Licenser
	s.ConvoyApp.A.Licenser = projectDisabledLicenser{Licenser: originalLicenser, disabledProjectID: s.DefaultProject.UID}
	defer func() { s.ConvoyApp.A.Licenser = originalLicenser }()

	endpointID := ulid.Make().String()
	_, err = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)
	url := fmt.Sprintf("/api/v1/projects/%s/events", otherProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.ConvoyApp.BuildDataPlaneRoutes().ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
	require.Empty(s.T(), recorder.jobs)
}

func (s *PublicEventIntegrationTestSuite) Test_DataPlaneBatchReplayEvent_RequiresEnabledProject() {
	originalLicenser := s.ConvoyApp.A.Licenser
	s.ConvoyApp.A.Licenser = projectDisabledLicenser{Licenser: originalLicenser, disabledProjectID: s.DefaultProject.UID}
	defer func() { s.ConvoyApp.A.Licenser = originalLicenser }()

	url := fmt.Sprintf("/api/v1/projects/%s/events/batchreplay", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	s.ConvoyApp.BuildDataPlaneRoutes().ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_DataPlaneReplayEndpointEvent_RequiresEnabledProject() {
	originalLicenser := s.ConvoyApp.A.Licenser
	s.ConvoyApp.A.Licenser = projectDisabledLicenser{Licenser: originalLicenser, disabledProjectID: s.DefaultProject.UID}
	defer func() { s.ConvoyApp.A.Licenser = originalLicenser }()

	url := fmt.Sprintf("/api/v1/projects/%s/events/%s/replay", s.DefaultProject.UID, ulid.Make().String())
	req := createRequest(http.MethodPut, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	s.ConvoyApp.BuildDataPlaneRoutes().ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateDynamicEvent() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	body := serialize(`{
            "url":"https://testing.com",
            "secret": "12345",
            "event_type":"*",
            "event_types":["*"],
            "data": {"name":"daniel"},
            "idempotency_key": "idem-key-1"
        }
}`)

	url := fmt.Sprintf("/api/v1/projects/%s/events/dynamic", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
	requireQueuedEventUID(s.T(), w, "*", "idem-key-1")
}

func (s *PublicEventIntegrationTestSuite) Test_CreateBroadcastEvent() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated

	// Just Before.
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)

	_, _ = testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"some.event"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})

	body := serialize(`{
            "event_type":"*",
            "data": {"name":"daniel"},
            "idempotency_key": "idem-key-1"
        }
}`)

	url := fmt.Sprintf("/api/v1/projects/%s/events/broadcast", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
	requireQueuedEventUID(s.T(), w, "*", "idem-key-1")
}

func (s *PublicEventIntegrationTestSuite) Test_CreateFanoutEvent_MultipleEndpoints() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated
	ownerID := ulid.Make().String()

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", ownerID, false, datastore.ActiveEndpointStatus)
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", ownerID, false, datastore.ActiveEndpointStatus)

	body := serialize(`{"owner_id":"%s", "event_type":"*", "data":{"level":"test"}}`, ownerID)

	url := fmt.Sprintf("/api/v1/projects/%s/events/fanout", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
	requireQueuedEventUID(s.T(), w, "*", "")
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_With_App_ID_Valid_Event() {
	endpointID := ulid.Make().String()
	appID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated

	// Just Before.
	// Create an Endpoint with an app ID
	endpoint := &datastore.Endpoint{
		UID:       endpointID,
		Name:      fmt.Sprintf("TestEndpoint-%s", endpointID),
		ProjectID: s.DefaultProject.UID,
		AppID:     appID,
		Url:       "http://localhost:8889",
		Status:    datastore.ActiveEndpointStatus,
		Secrets: datastore.Secrets{
			{UID: ulid.Make().String(), Value: "1234"},
		},
	}

	err := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB).CreateEndpoint(context.TODO(), endpoint, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	originalQueue := s.ConvoyApp.A.Queue
	recorder := &recordingQueuer{opts: originalQueue.Options()}
	s.ConvoyApp.A.Queue = recorder
	defer func() { s.ConvoyApp.A.Queue = originalQueue }()

	body := serialize(`{"app_id":"%s", "event_type":"*", "data":{"level":"test"}}`, appID)

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert. app_id addressing must behave like endpoint_id addressing:
	// the alias reaches the worker and subscription-less endpoints still get a
	// catch-all subscription auto-provisioned.
	require.Len(s.T(), recorder.jobs, 1)

	var queuedEvent task.CreateEvent
	err = msgpack.DecodeMsgPack(recorder.jobs[0].Payload, &queuedEvent)
	require.NoError(s.T(), err)
	require.Equal(s.T(), appID, queuedEvent.Params.AppID)
	require.True(s.T(), queuedEvent.CreateSubscription)
}

func (s *PublicEventIntegrationTestSuite) Test_CreateEndpointEvent_Endpoint_is_disabled() {
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated

	// Just Before.
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", true, datastore.ActiveEndpointStatus)

	body := serialize(`{"endpoint_id": "%s", "event_type":"*", "data":{"level":"test"}}`, endpointID)

	url := fmt.Sprintf("/api/v1/projects/%s/events", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_GetEndpointEvent_Valid_Event() {
	eventID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	event, err := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint, s.DefaultProject.UID, eventID, "*", "", []byte(`{}`))
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/events/%s", s.DefaultProject.UID, eventID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respEvent datastore.Event
	parseResponse(s.T(), w.Result(), &respEvent)
	require.Equal(s.T(), event.UID, respEvent.UID)
}

func (s *PublicEventIntegrationTestSuite) Test_ReplayEndpointEvent_Valid_Event() {
	eventID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	_, _ = testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint, s.DefaultProject.UID, eventID, "*", "", []byte(`{}`))

	url := fmt.Sprintf("/api/v1/projects/%s/events/%s/replay", s.DefaultProject.UID, eventID)
	req := createRequest(http.MethodPut, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_GetEndpointEvent_Event_not_found() {
	eventID := ulid.Make().String()
	expectedStatusCode := http.StatusNotFound

	url := fmt.Sprintf("/api/v1/projects/%s/events/%s", s.DefaultProject.UID, eventID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_GetEventDelivery_Valid_EventDelivery() {
	eventDeliveryID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	event, _ := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint, s.DefaultProject.UID, ulid.Make().String(), "*", "", []byte(`{}`))
	subscription, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"*"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})
	require.NoError(s.T(), err)

	eventDelivery, err := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, eventDeliveryID, datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/eventdeliveries/%s", s.DefaultProject.UID, eventDeliveryID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respEventDelivery datastore.EventDelivery
	parseResponse(s.T(), w.Result(), &respEventDelivery)
	require.Equal(s.T(), eventDelivery.UID, respEventDelivery.UID)
}

func (s *PublicEventIntegrationTestSuite) Test_GetEventDelivery_Valid_EventDelivery_RedirectToProjects() {
	s.T().Skip("Deprecated Redirects")
	//	eventDeliveryID := ulid.Make().String()
	//	expectedStatusCode := http.StatusTemporaryRedirect
	//
	//	// Just Before.
	//	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	//	_, _ = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, &datastore.Event{}, endpoint, s.DefaultProject.UID, eventDeliveryID, datastore.SuccessEventStatus, &datastore.Subscription{})
	//
	//	url := fmt.Sprintf("/api/v1/eventdeliveries/%s?groupID=%s", eventDeliveryID, s.DefaultProject.UID)
	//	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	//	w := httptest.NewRecorder()
	//
	//	// Act.
	//	s.Router.ServeHTTP(w, req)
	//
	//	// Assert.
	//	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_GetEventDelivery_Event_not_found() {
	eventDeliveryID := ulid.Make().String()
	expectedStatusCode := http.StatusNotFound

	url := fmt.Sprintf("/api/v1/projects/%s/eventdeliveries/%s", s.DefaultProject.UID, eventDeliveryID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_ResendEventDelivery_Valid_Resend() {
	eventDeliveryID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	event, err := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint, s.DefaultProject.UID, ulid.Make().String(), "*", "", []byte(`{}`))
	require.NoError(s.T(), err)

	subscription, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"*"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})
	require.NoError(s.T(), err)

	eventDelivery, err := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, eventDeliveryID, datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/eventdeliveries/%s/resend", s.DefaultProject.UID, eventDeliveryID)
	req := createRequest(http.MethodPut, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respEventDelivery datastore.EventDelivery
	parseResponse(s.T(), w.Result(), &respEventDelivery)
	require.Equal(s.T(), datastore.ScheduledEventStatus, respEventDelivery.Status)
	require.Equal(s.T(), eventDelivery.UID, respEventDelivery.UID)
}

func (s *PublicEventIntegrationTestSuite) Test_BatchRetryEventDelivery_Valid_EventDeliveries() {
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	event, _ := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint, s.DefaultProject.UID, ulid.Make().String(), "*", "", []byte(`{}`))
	subscription, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"*"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})
	require.NoError(s.T(), err)

	_, err = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	_, err = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	_, err = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/eventdeliveries/batchretry?endpointId=%s&eventId=%s&status=%s", s.DefaultProject.UID, endpoint.UID, event.UID, datastore.FailureEventStatus)
	req := createRequest(http.MethodPost, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicEventIntegrationTestSuite) Test_ForceResendEventDeliveries_Valid_EventDeliveries() {
	expectedStatusCode := http.StatusOK
	expectedMessage := "3 successful, 0 failed"

	// Just Before.
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	event, _ := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint, s.DefaultProject.UID, ulid.Make().String(), "*", "", []byte(`{}`))
	subscription, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"*"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})
	require.NoError(s.T(), err)

	e1, err := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, ulid.Make().String(), datastore.SuccessEventStatus, subscription)
	require.NoError(s.T(), err)

	e2, _ := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, ulid.Make().String(), datastore.SuccessEventStatus, subscription)
	e3, _ := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event, endpoint, s.DefaultProject.UID, ulid.Make().String(), datastore.SuccessEventStatus, subscription)

	url := fmt.Sprintf("/api/v1/projects/%s/eventdeliveries/forceresend", s.DefaultProject.UID)

	body := serialize(`{"ids":["%s", "%s", "%s"]}`, e1.UID, e2.UID, e3.UID)

	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	var response map[string]interface{}
	err = json.NewDecoder(w.Body).Decode(&response)
	require.NoError(s.T(), err)

	require.Equal(s.T(), expectedMessage, response["message"].(string))
}

func (s *PublicEventIntegrationTestSuite) Test_GetEventsPaged() {
	eventID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint1, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	vc := &datastore.VerifierConfig{
		Type: datastore.BasicAuthVerifier,
		BasicAuth: &datastore.BasicAuth{
			UserName: "Convoy",
			Password: "Convoy",
		},
	}

	_, err = testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, sourceID, ulid.Make().String(), "", vc, "", "")
	require.NoError(s.T(), err)

	e1, err := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint1, s.DefaultProject.UID, eventID, "*", sourceID, []byte(`{}`))
	require.NoError(s.T(), err)

	e2, err := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint1, s.DefaultProject.UID, ulid.Make().String(), "*", sourceID, []byte(`{}`))
	require.NoError(s.T(), err)

	endpoint2, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	_, err = testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint2, s.DefaultProject.UID, ulid.Make().String(), "*", sourceID, []byte(`{}`))
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/events?endpointId=%s&sourceId=%s", s.DefaultProject.UID, endpoint1.UID, sourceID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respEvents []datastore.Event
	resp := pagedResponse{Content: &respEvents}
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), 2, len(respEvents))

	v := []string{e1.UID, e2.UID}
	for i := range respEvents {
		require.Contains(s.T(), v, respEvents[i].UID)
	}
}

func (s *PublicEventIntegrationTestSuite) Test_GetEventDeliveriesPaged() {
	eventDeliveryID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before.
	endpoint1, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	endpoint2, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	subscription, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint1, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"*"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})
	require.NoError(s.T(), err)

	subscription2, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, &datastore.Source{}, endpoint2, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, &datastore.FilterConfiguration{
		EventTypes: []string{"*"},
		Filter:     datastore.FilterSchema{Headers: datastore.M{}, Body: datastore.M{}},
	})
	require.NoError(s.T(), err)

	event1, err := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint1, s.DefaultProject.UID, ulid.Make().String(), "*", "", []byte(`{}`))
	require.NoError(s.T(), err)

	d1, err := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event1, endpoint1, s.DefaultProject.UID, eventDeliveryID, datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	d2, err := testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event1, endpoint1, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription)
	require.NoError(s.T(), err)

	_, err = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event1, endpoint1, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription2)
	require.NoError(s.T(), err)

	_, err = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event1, endpoint1, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription2)
	require.NoError(s.T(), err)

	event2, err := testdb.SeedEvent(s.ConvoyApp.A.DB, endpoint2, s.DefaultProject.UID, ulid.Make().String(), "*", "", []byte(`{}`))
	require.NoError(s.T(), err)

	_, err = testdb.SeedEventDelivery(s.ConvoyApp.A.DB, event2, endpoint2, s.DefaultProject.UID, ulid.Make().String(), datastore.FailureEventStatus, subscription2)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/eventdeliveries?endpointId=%s&subscriptionId=%s", s.DefaultProject.UID, endpoint1.UID, subscription.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respEvents []datastore.EventDelivery
	resp := pagedResponse{Content: &respEvents}
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), 2, len(respEvents))

	v := []*datastore.EventDelivery{d2, d1}
	for i, delivery := range v {
		require.Equal(s.T(), respEvents[i].UID, delivery.UID)
	}
}

func TestPublicEventIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicEventIntegrationTestSuite))
}

type PublicPortalLinkIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultOrg     *datastore.Organisation
	DefaultProject *datastore.Project
	DefaultUser    *datastore.User
	APIKey         string
	PersonalAPIKey string
}

func (s *PublicPortalLinkIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicPortalLinkIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)
	s.DefaultUser = user

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, org.UID)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, _ = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicPortalLinkIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_CreatePortalLink() {
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
	expectedStatusCode := http.StatusCreated

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"name": "test_portal_link",
		"owner_id": "%s"
	}`, endpoint1.OwnerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &resp)

	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), resp.ProjectID, resp.UID)
	require.NoError(s.T(), err)

	require.Equal(s.T(), resp.UID, pl.UID)
	require.Contains(s.T(), resp.URL, fmt.Sprintf("https://app.convoy.io/portal?token=%s", pl.Token))
	require.Equal(s.T(), resp.Name, pl.Name)
	require.Equal(s.T(), resp.Endpoints, []string(pl.Endpoints))
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_GetPortalLinkByID_PortalLinkNotFound() {
	portalLinkID := "123"

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links/%s", s.DefaultProject.UID, portalLinkID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusNotFound, w.Code)
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_GetPortalLinkByID_ValidPortalLink() {
	// Just Before
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test"+ulid.Make().String(), false, datastore.ActiveEndpointStatus)
	portalLink, _ := testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, endpoint.OwnerID)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links/%s", s.DefaultProject.UID, portalLink.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var resp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &resp)

	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), resp.ProjectID, resp.UID)

	require.NoError(s.T(), err)

	require.Equal(s.T(), resp.UID, pl.UID)
	require.Contains(s.T(), resp.URL, fmt.Sprintf("https://app.convoy.io/portal?token=%s", pl.Token))
	require.Equal(s.T(), resp.Name, pl.Name)
	require.Equal(s.T(), resp.Endpoints, []string(pl.Endpoints))
	require.Equal(s.T(), 1, resp.EndpointCount)
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_GetPortalLinks_ValidPortalLinks() {
	r := rand.New(rand.NewSource(time.Now().Unix()))
	totalLinks := r.Intn(5)

	// Just Before
	for i := 0; i < totalLinks; i++ {
		endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
		require.NoError(s.T(), err)

		_, err = testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, endpoint.OwnerID)
		require.NoError(s.T(), err)
	}

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var resp pagedResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), totalLinks, len(resp.Content.([]interface{})))
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_GetPortalLinks_ValidPortalLinks_FilterByEndpointID() {
	r := rand.New(rand.NewSource(time.Now().Unix()))
	totalLinks := r.Intn(5)

	// Just Before
	for i := 0; i < totalLinks; i++ {
		endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
		require.NoError(s.T(), err)

		_, err = testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, endpoint.OwnerID)
		require.NoError(s.T(), err)
	}

	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
	_, _ = testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, endpoint.OwnerID)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links?endpointId=%s", s.DefaultProject.UID, endpoint.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var resp pagedResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), 1, len(resp.Content.([]interface{})))
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_UpdatePortalLinks() {
	// Just Before
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
	_, _ = testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
	portalLink, _ := testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, endpoint1.OwnerID)

	url := fmt.Sprintf("/api/v1/projects/%s/portal-links/%s", s.DefaultProject.UID, portalLink.UID)
	body := serialize(`{
		    "name": "test_portal_link",
			"owner_id": "%s"
		}`, endpoint1.OwnerID)

	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusAccepted, w.Code)

	// Deep Assert
	var resp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &resp)

	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), resp.ProjectID, resp.UID)

	require.NoError(s.T(), err)

	require.Equal(s.T(), resp.UID, pl.UID)
	require.Contains(s.T(), resp.URL, fmt.Sprintf("https://app.convoy.io/portal?token=%s", pl.Token))
	require.Equal(s.T(), resp.Name, pl.Name)
	require.Equal(s.T(), resp.Endpoints, []string(pl.Endpoints))
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_CreatePortalLink_WithEndpointsArray_UpdatesOwnerID() {
	// Test creating portal link with endpoints array - migration sets flag, business logic updates endpoint owner_id
	endpointID := ulid.Make().String()
	ownerID := endpointID + "-endpoint-link"

	// Create endpoint without owner_id initially
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "test-endpoint", "", false, datastore.ActiveEndpointStatus)

	// Clear owner_id to simulate endpoint without owner_id
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint1.OwnerID = ""
	err := endpointRepo.UpdateEndpoint(context.Background(), endpoint1, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	// Verify endpoint has no owner_id initially
	endpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), endpoint.OwnerID)

	expectedStatusCode := http.StatusCreated

	// Arrange Request - using endpoints array with owner_id (migration will set flag, business logic will update)
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"can_manage_endpoint": true,
		"endpoints": [
			"%s"
		],
		"name": "endpoint-link",
		"owner_id": "%s"
	}`, endpointID, ownerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	req.Header.Set(VersionHeader, "2024-04-01")
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert - Parse response from w
	var resp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &resp)

	// Assert all response fields from create
	require.NotEmpty(s.T(), resp.UID, "UID should not be empty")
	require.Equal(s.T(), "endpoint-link", resp.Name)
	require.Equal(s.T(), s.DefaultProject.UID, resp.ProjectID)
	require.Equal(s.T(), ownerID, resp.OwnerID)
	require.Equal(s.T(), true, resp.CanManageEndpoint)
	require.Equal(s.T(), 1, resp.EndpointCount, "Endpoint should be linked via owner_id mechanism")
	require.NotEmpty(s.T(), resp.Token, "Token should not be empty")
	require.NotEmpty(s.T(), resp.URL, "URL should not be empty")
	require.Contains(s.T(), resp.URL, resp.Token, "URL should contain the token")
	require.Equal(s.T(), datastore.PortalAuthTypeStaticToken, resp.AuthType)
	require.NotZero(s.T(), resp.CreatedAt, "CreatedAt should be set")
	require.NotZero(s.T(), resp.UpdatedAt, "UpdatedAt should be set")
	require.False(s.T(), resp.DeletedAt.Valid, "DeletedAt should not be set")
	// Note: Endpoints array may be null/empty since it's deprecated - endpoints are linked via owner_id mechanism
	// EndpointsMetadata may be populated with endpoint details

	// Verify against database
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), resp.ProjectID, resp.UID)
	require.NoError(s.T(), err)

	// Assert response matches database
	require.Equal(s.T(), resp.UID, pl.UID)
	require.Equal(s.T(), resp.Name, pl.Name)
	require.Equal(s.T(), resp.ProjectID, pl.ProjectID)
	require.Equal(s.T(), resp.OwnerID, pl.OwnerID)
	require.Equal(s.T(), resp.CanManageEndpoint, pl.CanManageEndpoint)
	require.Equal(s.T(), resp.Token, pl.Token)
	require.Equal(s.T(), resp.AuthType, pl.AuthType)
	// Compare times in UTC to avoid timezone issues
	require.Equal(s.T(), resp.CreatedAt.UTC(), pl.CreatedAt.UTC())
	require.Equal(s.T(), resp.UpdatedAt.UTC(), pl.UpdatedAt.UTC())
	require.Equal(s.T(), resp.EndpointCount, pl.EndpointCount, "Response EndpointCount should match database")

	// Verify endpoint's owner_id was set by the business logic
	updatedEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), ownerID, updatedEndpoint.OwnerID, "Endpoint owner_id should be updated")
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_CreatePortalLink_WithoutEndpointsArray_WithOwnerID() {
	// Test creating portal link with only owner_id (no endpoints array) - normal flow
	// Endpoints with matching owner_id should be automatically linked
	endpointID := ulid.Make().String()
	ownerID := endpointID + "-endpoint-link"

	// First, create an endpoint with the owner_id already set
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "test-endpoint", "", false, datastore.ActiveEndpointStatus)
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint1.OwnerID = ownerID
	err := endpointRepo.UpdateEndpoint(context.Background(), endpoint1, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	// Verify endpoint has owner_id set
	endpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), ownerID, endpoint.OwnerID, "Endpoint should have owner_id set")

	expectedStatusCode := http.StatusCreated

	// Arrange Request - create portal link with only owner_id (no endpoints array)
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"can_manage_endpoint": true,
		"name": "endpoint-link",
		"owner_id": "%s"
	}`, ownerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	req.Header.Set(VersionHeader, "2025-11-24") // Use new API version
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert - Parse response from w
	var resp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &resp)

	// Assert all response fields from create
	require.NotEmpty(s.T(), resp.UID, "UID should not be empty")
	require.Equal(s.T(), "endpoint-link", resp.Name)
	require.Equal(s.T(), s.DefaultProject.UID, resp.ProjectID)
	require.Equal(s.T(), ownerID, resp.OwnerID)
	require.Equal(s.T(), true, resp.CanManageEndpoint)
	require.Equal(s.T(), 1, resp.EndpointCount, "Endpoint should be automatically linked via owner_id")
	require.NotEmpty(s.T(), resp.Token, "Token should not be empty")
	require.NotEmpty(s.T(), resp.URL, "URL should not be empty")
	require.Contains(s.T(), resp.URL, resp.Token, "URL should contain the token")
	require.Equal(s.T(), datastore.PortalAuthTypeStaticToken, resp.AuthType)
	require.NotZero(s.T(), resp.CreatedAt, "CreatedAt should be set")
	require.NotZero(s.T(), resp.UpdatedAt, "UpdatedAt should be set")
	require.False(s.T(), resp.DeletedAt.Valid, "DeletedAt should not be set")

	// Verify against database
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), resp.ProjectID, resp.UID)
	require.NoError(s.T(), err)

	// Assert response matches database
	require.Equal(s.T(), resp.UID, pl.UID)
	require.Equal(s.T(), resp.Name, pl.Name)
	require.Equal(s.T(), resp.ProjectID, pl.ProjectID)
	require.Equal(s.T(), resp.OwnerID, pl.OwnerID)
	require.Equal(s.T(), resp.CanManageEndpoint, pl.CanManageEndpoint)
	require.Equal(s.T(), resp.Token, pl.Token)
	require.Equal(s.T(), resp.AuthType, pl.AuthType)
	// Compare times in UTC to avoid timezone issues
	require.Equal(s.T(), resp.CreatedAt.UTC(), pl.CreatedAt.UTC())
	require.Equal(s.T(), resp.UpdatedAt.UTC(), pl.UpdatedAt.UTC())
	require.Equal(s.T(), resp.EndpointCount, pl.EndpointCount, "Response EndpointCount should match database")
	require.Equal(s.T(), 1, pl.EndpointCount, "Portal link should have 1 endpoint linked via owner_id")

	// Verify endpoint still has owner_id (should not be changed)
	updatedEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), ownerID, updatedEndpoint.OwnerID, "Endpoint owner_id should remain unchanged")
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_ListPortalLinks_WithEndpointsArray_ShowsCorrectEndpointCount() {
	// Test that the list endpoint shows correct EndpointCount when portal link is created with endpoints array
	// This test demonstrates the bug fix: before the fix, list would show 0 endpoints;
	// after the fix, it should show 1 endpoint
	endpointID := ulid.Make().String()
	ownerID := endpointID + "-endpoint-link"

	// Create endpoint without owner_id initially
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "test-endpoint", "", false, datastore.ActiveEndpointStatus)

	// Clear owner_id to simulate endpoint without owner_id
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint1.OwnerID = ""
	err := endpointRepo.UpdateEndpoint(context.Background(), endpoint1, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	// Verify endpoint has no owner_id initially
	endpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), endpoint.OwnerID)

	// Create portal link with endpoints array (using migration path)
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"can_manage_endpoint": true,
		"endpoints": [
			"%s"
		],
		"name": "endpoint-link",
		"owner_id": "%s"
	}`, endpointID, ownerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	req.Header.Set(VersionHeader, "2024-04-01")
	w := httptest.NewRecorder()

	// Act - Create portal link
	s.Router.ServeHTTP(w, req)

	// Assert - Portal link created successfully
	require.Equal(s.T(), http.StatusCreated, w.Code)

	var createResp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &createResp)
	require.Equal(s.T(), 1, createResp.EndpointCount, "Create response should show 1 endpoint")

	// Now test the LIST endpoint - this is where the bug was
	// Before fix: would show 0 endpoints
	// After fix: should show 1 endpoint
	listURL := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	listReq := createRequest(http.MethodGet, listURL, s.APIKey, nil)
	listW := httptest.NewRecorder()

	// Act - List portal links
	s.Router.ServeHTTP(listW, listReq)

	// Assert - List should return 200
	require.Equal(s.T(), http.StatusOK, listW.Code)

	// Parse list response
	var listResp pagedResponse
	parseResponse(s.T(), listW.Result(), &listResp)

	// Find the portal link we just created in the list
	var foundPortalLink *datastore.PortalLinkResponse
	content := listResp.Content.([]interface{})
	for _, item := range content {
		itemBytes, _ := json.Marshal(item)
		var pl datastore.PortalLinkResponse
		json.Unmarshal(itemBytes, &pl)
		if pl.UID == createResp.UID {
			foundPortalLink = &pl
			break
		}
	}

	require.NotNil(s.T(), foundPortalLink, "Portal link should be found in list")
	// This is the key assertion - before the fix, this would be 0
	// After the fix, it should be 1
	require.Equal(s.T(), 1, foundPortalLink.EndpointCount, "List endpoint should show correct EndpointCount (1), not 0. This demonstrates the bug fix where upsertPortalLinkEndpoint now runs AFTER updateEndpointOwnerIDs")
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_CreatePortalLink_WithEndpointsArray_RollbackRemovesOwnerID() {
	// Test that when an error occurs, the transaction rolls back and endpoint owner_id is NOT updated
	endpointID := ulid.Make().String()
	ownerID := endpointID + "-endpoint-link"

	// Create endpoint without owner_id initially
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "test-endpoint", "", false, datastore.ActiveEndpointStatus)

	// Clear owner_id to simulate endpoint without owner_id
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint1.OwnerID = ""
	err := endpointRepo.UpdateEndpoint(context.Background(), endpoint1, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	// Verify endpoint has no owner_id initially
	endpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), endpoint.OwnerID)

	expectedStatusCode := http.StatusBadRequest

	// Arrange Request - using endpoints array with owner_id but invalid auth_type to trigger validation error
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links", s.DefaultProject.UID)
	plainBody := fmt.Sprintf(`{
		"can_manage_endpoint": true,
		"endpoints": [
			"%s"
		],
		"name": "endpoint-link",
		"owner_id": "%s",
		"auth_type": "invalid_auth_type"
	}`, endpointID, ownerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	req.Header.Set(VersionHeader, "2024-04-01")
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert - should fail with validation error
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Verify endpoint owner_id was NOT updated (rollback occurred)
	updatedEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), updatedEndpoint.OwnerID, "Endpoint owner_id should remain empty after rollback")

	// Verify portal link was NOT created (transaction rolled back)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	_, err = portalLinkRepo.GetPortalLinkByOwnerID(context.Background(), s.DefaultProject.UID, ownerID)
	require.ErrorIs(s.T(), err, datastore.ErrPortalLinkNotFound, "Portal link should not be created due to validation error")
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_UpdatePortalLink_WithEndpointsArray_UpdatesOwnerID() {
	// Test updating portal link with endpoints array - migration sets flag, business logic updates endpoint owner_id
	endpointID := ulid.Make().String()
	ownerID := endpointID + "-endpoint-link"

	// Create endpoint without owner_id initially
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "test-endpoint", "", false, datastore.ActiveEndpointStatus)

	// Clear owner_id to simulate endpoint without owner_id
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint1.OwnerID = ""
	err := endpointRepo.UpdateEndpoint(context.Background(), endpoint1, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	// Verify endpoint has no owner_id initially
	endpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), endpoint.OwnerID)

	// Create a portal link first
	portalLink, _ := testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, ownerID)

	expectedStatusCode := http.StatusAccepted

	// Arrange Request - using endpoints array with owner_id (migration will set flag, business logic will update)
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links/%s", s.DefaultProject.UID, portalLink.UID)
	plainBody := fmt.Sprintf(`{
		"can_manage_endpoint": true,
		"endpoints": [
			"%s"
		],
		"name": "updated-endpoint-link",
		"owner_id": "%s"
	}`, endpointID, ownerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	req.Header.Set(VersionHeader, "2024-04-01")
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert
	var resp datastore.PortalLinkResponse
	parseResponse(s.T(), w.Result(), &resp)

	// Assert response fields
	require.Equal(s.T(), "updated-endpoint-link", resp.Name)
	require.Equal(s.T(), ownerID, resp.OwnerID)
	require.Equal(s.T(), true, resp.CanManageEndpoint)
	// Endpoint should be linked via owner_id mechanism - response should show correct count
	require.Equal(s.T(), 1, resp.EndpointCount, "Update response should show correct EndpointCount (1)")

	// Verify against database
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), resp.ProjectID, resp.UID)
	require.NoError(s.T(), err)

	require.Equal(s.T(), resp.UID, pl.UID)
	require.Equal(s.T(), resp.Name, pl.Name)
	require.Equal(s.T(), resp.OwnerID, pl.OwnerID)
	require.Equal(s.T(), resp.CanManageEndpoint, pl.CanManageEndpoint)
	require.Equal(s.T(), resp.EndpointCount, pl.EndpointCount, "Response EndpointCount should match database")

	// Verify endpoint's owner_id was set by the business logic
	updatedEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), ownerID, updatedEndpoint.OwnerID)
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_UpdatePortalLink_WithEndpointsArray_RollbackRemovesOwnerID() {
	// Test that when an error occurs, the transaction rolls back and endpoint owner_id is NOT updated
	endpointID := ulid.Make().String()
	ownerID := endpointID + "-endpoint-link"

	// Create endpoint without owner_id initially
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "test-endpoint", "", false, datastore.ActiveEndpointStatus)

	// Clear owner_id to simulate endpoint without owner_id
	endpointRepo := endpoints.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	endpoint1.OwnerID = ""
	err := endpointRepo.UpdateEndpoint(context.Background(), endpoint1, s.DefaultProject.UID)
	require.NoError(s.T(), err)

	// Verify endpoint has no owner_id initially
	endpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), endpoint.OwnerID)

	// Create a portal link first
	portalLink, _ := testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, ownerID)

	expectedStatusCode := http.StatusBadRequest

	// Arrange Request - using endpoints array with owner_id but invalid auth_type to trigger validation error
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links/%s", s.DefaultProject.UID, portalLink.UID)
	plainBody := fmt.Sprintf(`{
		"can_manage_endpoint": true,
		"endpoints": [
			"%s"
		],
		"name": "updated-endpoint-link",
		"owner_id": "%s",
		"auth_type": "invalid_auth_type"
	}`, endpointID, ownerID)
	body := strings.NewReader(plainBody)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	req.Header.Set(VersionHeader, "2024-04-01")
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert - should fail with validation error
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Verify endpoint owner_id was NOT updated (rollback occurred)
	updatedEndpoint, err := endpointRepo.FindEndpointByID(context.Background(), endpointID, s.DefaultProject.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), updatedEndpoint.OwnerID, "Endpoint owner_id should remain empty after rollback")

	// Verify portal link was NOT updated (transaction rolled back)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	pl, err := portalLinkRepo.GetPortalLink(context.Background(), s.DefaultProject.UID, portalLink.UID)
	require.NoError(s.T(), err)
	// Portal link should still have original values
	require.Equal(s.T(), portalLink.Name, pl.Name, "Portal link name should not be updated due to validation error")
}

func (s *PublicPortalLinkIntegrationTestSuite) Test_RevokePortalLink() {
	// Just Before
	endpoint1, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, "", ulid.Make().String(), "test", false, datastore.ActiveEndpointStatus)
	portalLink, _ := testdb.SeedPortalLink(s.ConvoyApp.A.DB, s.DefaultProject, endpoint1.OwnerID)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/portal-links/%s/revoke", s.DefaultProject.UID, portalLink.UID)
	req := createRequest(http.MethodPut, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert.
	plRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	_, err := plRepo.GetPortalLink(context.Background(), s.DefaultProject.UID, portalLink.UID)
	require.ErrorIs(s.T(), err, datastore.ErrPortalLinkNotFound)
}

func TestPublicPortalLinkIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicPortalLinkIntegrationTestSuite))
}

type PublicProjectIntegrationTestSuite struct {
	suite.Suite
	DB              database.Database
	Router          http.Handler
	ConvoyApp       *ApplicationHandler
	AuthenticatorFn AuthenticatorFn
	DefaultOrg      *datastore.Organisation
	DefaultProject  *datastore.Project
	DefaultUser     *datastore.User
}

func (s *PublicProjectIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicProjectIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)
	s.DefaultUser = user

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)
	s.DefaultOrg = org

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, s.DefaultOrg.UID)
	require.NoError(s.T(), err)

	s.AuthenticatorFn = authenticateRequest(&models.LoginUser{
		Username: user.Email,
		Password: testdb.DefaultUserPassword,
	})

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy-with-all-realms.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicProjectIntegrationTestSuite) TestGetProjectWithPersonalAPIKey() {
	expectedStatusCode := http.StatusOK

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), s.DefaultUser.UID)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, key, nil)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	var respProject datastore.Project
	parseResponse(s.T(), w.Result(), &respProject)

	require.Equal(s.T(), s.DefaultProject.UID, respProject.UID)
	require.Equal(s.T(), s.DefaultProject.Name, respProject.Name)
}

func (s *PublicProjectIntegrationTestSuite) TestGetProjectWithPersonalAPIKey_UnauthorizedRole() {
	expectedStatusCode := http.StatusBadRequest

	user, err := testdb.SeedUser(s.ConvoyApp.A.DB, fmt.Sprintf("invite.%d@test.com", time.Now().UnixNano()), testdb.DefaultUserPassword)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), user.UID)
	require.NoError(s.T(), err)

	orgID := s.DefaultProject.OrganisationID
	url := fmt.Sprintf("/api/v1/projects/%s?orgID=%s", s.DefaultProject.UID, orgID)
	req := createRequest(http.MethodGet, url, key, nil)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicProjectIntegrationTestSuite) TestDeleteProjectWithPersonalAPIKey() {
	expectedStatusCode := http.StatusOK
	projectID := ulid.Make().String()

	// Just Before.
	project, err := testdb.SeedProject(s.ConvoyApp.A.DB, projectID, "test", s.DefaultOrg.UID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), s.DefaultUser.UID)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s", project.UID)
	req := createRequest(http.MethodDelete, url, key, nil)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	projectRepo := projects.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	_, err = projectRepo.FetchProjectByID(context.Background(), projectID)
	require.Equal(s.T(), datastore.ErrProjectNotFound, err)
}

func (s *PublicProjectIntegrationTestSuite) TestDeleteProjectWithPersonalAPIKey_UnauthorizedRole() {
	expectedStatusCode := http.StatusBadRequest

	user, err := testdb.SeedUser(s.ConvoyApp.A.DB, fmt.Sprintf("invite.%d@test.com", time.Now().UnixNano()), testdb.DefaultUserPassword)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), user.UID)
	require.NoError(s.T(), err)

	orgID := s.DefaultProject.OrganisationID
	url := fmt.Sprintf("/api/v1/projects/%s?orgID=%s", s.DefaultProject.UID, orgID)
	req := createRequest(http.MethodDelete, url, key, nil)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicProjectIntegrationTestSuite) TestCreateProjectWithPersonalAPIKey() {
	expectedStatusCode := http.StatusCreated

	body := serialize(`{
    "name": "test-project",
	"type": "outgoing",
    "logo_url": "",
    "config": {
        "strategy": {
            "type": "linear",
            "duration": 10,
            "retry_count": 2
        },
        "signature": {
            "header": "X-Convoy-Signature",
            "hash": "SHA512"
        },
        "disable_endpoint": false,
        "replay_attacks": false,
        "ratelimit": {
            "count": 8000,
            "duration": 60
        }
    }
}`)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), s.DefaultUser.UID)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects?orgID=%s", s.DefaultOrg.UID)

	req := createRequest(http.MethodPost, url, key, body)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	var respProject models.CreateProjectResponse
	parseResponse(s.T(), w.Result(), &respProject)
	require.NotEmpty(s.T(), respProject.Project.UID)
	require.Equal(s.T(), 8000, respProject.Project.Config.RateLimit.Count)
	require.Equal(s.T(), uint64(60), respProject.Project.Config.RateLimit.Duration)
	require.Equal(s.T(), "test-project", respProject.Project.Name)
	require.Equal(s.T(), "test-project's default key", respProject.APIKey.Name)

	require.Equal(s.T(), auth.RoleProjectAdmin, respProject.APIKey.Role.Type)
	require.Equal(s.T(), respProject.Project.UID, respProject.APIKey.Role.Project)
	require.Equal(s.T(), "test-project's default key", respProject.APIKey.Name)
	require.NotEmpty(s.T(), respProject.APIKey.Key)
}

func (s *PublicProjectIntegrationTestSuite) TestCreateProjectWithPersonalAPIKey_UnauthorizedRole() {
	expectedStatusCode := http.StatusForbidden

	body := serialize(`{
        "name": "test-project",
        "type": "outgoing",
        "logo_url": "",
        "config": {
            "strategy": {
                "type": "linear",
                "duration": 10,
                "retry_count": 2
            },
            "signature": {
                "header": "X-Convoy-Signature",
                "hash": "SHA512"
            },
            "disable_endpoint": false,
            "replay_attacks": false,
            "ratelimit": {
                "count": 8000,
                "duration": 60
            }
        }
    }`)

	user, err := testdb.SeedUser(s.ConvoyApp.A.DB, fmt.Sprintf("invite.%d@test.com", time.Now().UnixNano()), testdb.DefaultUserPassword)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), user.UID)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects?orgID=%s", s.DefaultOrg.UID)
	req := createRequest(http.MethodPost, url, key, body)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicProjectIntegrationTestSuite) TestUpdateProjectWithPersonalAPIKey() {
	expectedStatusCode := http.StatusAccepted
	projectID := ulid.Make().String()

	// Just Before.
	project, err := testdb.SeedProject(s.ConvoyApp.A.DB, projectID, "test", s.DefaultOrg.UID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), s.DefaultUser.UID)
	require.NoError(s.T(), err)

	body := serialize(`{"name":"update_project"}`)
	url := fmt.Sprintf("/api/v1/projects/%s", project.UID)
	req := createRequest(http.MethodPut, url, key, body)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	var respProject datastore.Project
	parseResponse(s.T(), w.Result(), &respProject)

	require.Equal(s.T(), projectID, respProject.UID)
	require.Equal(s.T(), "update_project", respProject.Name)
}

func (s *PublicProjectIntegrationTestSuite) TestUpdateProjectWithPersonalAPIKey_UnauthorizedRole() {
	expectedStatusCode := http.StatusBadRequest

	user, err := testdb.SeedUser(s.ConvoyApp.A.DB, fmt.Sprintf("invite.%d@test.com", time.Now().UnixNano()), testdb.DefaultUserPassword)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), user.UID)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s", s.DefaultProject.UID)
	body := serialize(`{"name": "updatedproject"}`)
	req := createRequest(http.MethodPut, url, key, body)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)
}

func (s *PublicProjectIntegrationTestSuite) TestGetProjectsWithPersonalAPIKey() {
	expectedStatusCode := http.StatusOK

	// Just Before.
	project1, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "vve", s.DefaultOrg.UID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	project2, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "bbv", s.DefaultOrg.UID, datastore.OutgoingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	_, key, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, auth.Role{}, ulid.Make().String(), "test", string(datastore.PersonalKey), s.DefaultUser.UID)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects?orgID=%s", s.DefaultOrg.UID)
	req := createRequest(http.MethodGet, url, key, nil)

	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	var projects []*datastore.Project
	parseResponse(s.T(), w.Result(), &projects)
	require.Equal(s.T(), 3, len(projects))

	v := []string{projects[0].UID, projects[1].UID, projects[2].UID}
	require.Contains(s.T(), v, project1.UID)
	require.Contains(s.T(), v, project2.UID)
	require.Contains(s.T(), v, s.DefaultProject.UID)
}

func (s *PublicProjectIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func TestPublicProjectIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicProjectIntegrationTestSuite))
}

type PublicSourceIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultOrg     *datastore.Organisation
	DefaultProject *datastore.Project
	DefaultUser    *datastore.User
	APIKey         string
}

func (s *PublicSourceIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicSourceIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)
	s.DefaultUser = user

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)
	s.DefaultOrg = org

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, s.DefaultOrg.UID)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, _ = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	// orgRepo := postgres.NewOrgRepo(s.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicSourceIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicSourceIntegrationTestSuite) Test_GetSourceByID_SourceNotFound() {
	sourceID := "123"

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/sources/%s", s.DefaultProject.UID, sourceID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusNotFound, w.Code)
}

func (s *PublicSourceIntegrationTestSuite) Test_GetSourceBy_ValidSource() {
	sourceID := "123456789"

	// Just Before
	_, _ = testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, sourceID, "", "", nil, "", "")

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/sources/%s", s.DefaultProject.UID, sourceID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var source datastore.Source
	parseResponse(s.T(), w.Result(), &source)

	sourceRepo := sources.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbSource, err := sourceRepo.FindSourceByID(context.Background(), s.DefaultProject.UID, sourceID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), source.UID, dbSource.UID)
	require.Equal(s.T(), source.Name, dbSource.Name)
	require.Equal(s.T(), source.MaskID, dbSource.MaskID)
}

func (s *PublicSourceIntegrationTestSuite) Test_GetSource_ValidSources() {
	r := rand.New(rand.NewSource(time.Now().Unix()))
	totalSources := r.Intn(5)

	// Just Before
	for i := 0; i < totalSources; i++ {
		_, err := testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, "", "", "", nil, "", "")
		require.NoError(s.T(), err)
	}

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/sources", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var resp pagedResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), totalSources, len(resp.Content.([]interface{})))
}

func (s *PublicSourceIntegrationTestSuite) Test_CreateSource() {
	body := serialize(`{
		"name": "convoy-prod",
		"type": "http",
		"is_disabled": false,
        "custom_response": {
            "body": "[accepted]",
            "content_type": "text/plain"
        },
		"verifier": {
			"type": "hmac",
			"hmac": {
				"encoding": "base64",
				"header": "X-Convoy-Header",
				"hash": "SHA512",
				"secret": "convoy-secret"
			}
		}
	}`)

	url := fmt.Sprintf("/api/v1/projects/%s/sources", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusCreated, w.Code)

	var source datastore.Source
	parseResponse(s.T(), w.Result(), &source)

	require.NotEmpty(s.T(), source.UID)
	require.Equal(s.T(), "convoy-prod", source.Name)
	require.Equal(s.T(), datastore.SourceType("http"), source.Type)
	require.Equal(s.T(), datastore.VerifierType("hmac"), source.Verifier.Type)
	require.Equal(s.T(), "[accepted]", source.CustomResponse.Body)
	require.Equal(s.T(), "text/plain", source.CustomResponse.ContentType)
}

func (s *PublicSourceIntegrationTestSuite) Test_TestSourceFunction_RequiresTransformationsLicense() {
	originalLicenser := s.ConvoyApp.A.Licenser
	s.ConvoyApp.A.Licenser = transformationsDisabledLicenser{Licenser: originalLicenser}
	defer func() { s.ConvoyApp.A.Licenser = originalLicenser }()

	body := serialize(`{
		"function": "function transform(payload) { return payload; }",
		"payload": {"name": "test"}
	}`)
	url := fmt.Sprintf("/api/v1/projects/%s/sources/test_function", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSourceIntegrationTestSuite) Test_CreateSource_RedirectToProjects() {
	s.T().Skip("Deprecated Redirects")
	//	bodyStr := `{
	//		"name": "convoy-prod",
	//		"type": "http",
	//		"is_disabled": false,
	//		"verifier": {
	//			"type": "hmac",
	//			"hmac": {
	//				"encoding": "base64",
	//				"header": "X-Convoy-Header",
	//				"hash": "SHA512",
	//				"secret": "convoy-secret"
	//			}
	//		}
	//	}`
	//
	//	url := fmt.Sprintf("/api/v1/sources?groupID=%s", s.DefaultProject.UID)
	//	body := serialize(bodyStr)
	//	req := createRequest(http.MethodPost, url, s.APIKey, body)
	//	w := httptest.NewRecorder()
	//
	//	// Act
	//	s.Router.ServeHTTP(w, req)
	//
	//	// Assert
	//	require.Equal(s.T(), http.StatusTemporaryRedirect, w.Code)
}

func (s *PublicSourceIntegrationTestSuite) Test_CreateSource_NoName() {
	body := serialize(`{
		"type": "http",
		"is_disabled": false,
		"verifier": {
			"type": "hmac",
			"hmac": {
				"encoding": "base64",
				"header": "X-Convoy-Header",
				"hash": "SHA512",
				"secret": "convoy-secret"
			}
		}
	}`)

	url := fmt.Sprintf("/api/v1/projects/%s/sources", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSourceIntegrationTestSuite) Test_CreateSource_InvalidSourceType() {
	body := serialize(`{
		"name": "convoy-prod",
		"type": "some-random-source-type",
		"is_disabled": false,
		"verifier": {
			"type": "hmac",
			"hmac": {
				"encoding": "base64",
				"header": "X-Convoy-Header",
				"hash": "SHA512",
				"secret": "convoy-secret"
			}
		}
	}`)

	url := fmt.Sprintf("/api/v1/projects/%s/sources", s.DefaultProject.UID)

	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSourceIntegrationTestSuite) Test_UpdateSource() {
	name := "updated-convoy-prod"
	isDisabled := randBool()
	sourceID := ulid.Make().String()

	// Just Before
	_, _ = testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, sourceID, "", "", nil, `{name:"daniel"}`, "application/json")

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/sources/%s", s.DefaultProject.UID, sourceID)
	body := serialize(`{
		"name": "%s",
		"type": "http",
		"is_disabled": %t,
        "custom_response": {
            "body": "[tee]",
            "content_type": "text/plain"
        },
		"verifier": {
			"type": "hmac",
			"hmac": {
				"encoding": "hex",
				"header": "X-Convoy-Header",
				"hash": "SHA512",
				"secret": "convoy-secret"
			}
		}
	}`, name, !isDisabled)

	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusAccepted, w.Code)

	// Deep Asset
	var source datastore.Source
	parseResponse(s.T(), w.Result(), &source)

	sourceRepo := sources.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	dbSource, err := sourceRepo.FindSourceByID(context.Background(), s.DefaultProject.UID, sourceID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), source.UID, dbSource.UID)
	require.Equal(s.T(), name, dbSource.Name)
	require.Equal(s.T(), !isDisabled, dbSource.IsDisabled)
	require.Equal(s.T(), "[tee]", source.CustomResponse.Body)
	require.Equal(s.T(), "text/plain", source.CustomResponse.ContentType)
}

func (s *PublicSourceIntegrationTestSuite) Test_DeleteSource() {
	sourceID := ulid.Make().String()

	// Just Before.
	_, _ = testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, sourceID, "", "", nil, "", "")

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/sources/%s", s.DefaultProject.UID, sourceID)
	req := createRequest(http.MethodDelete, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert.
	sourceRepo := sources.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	_, err := sourceRepo.FindSourceByID(context.Background(), s.DefaultProject.UID, sourceID)
	require.ErrorIs(s.T(), err, datastore.ErrSourceNotFound)
}

func TestPublicSourceIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicSourceIntegrationTestSuite))
}

type PublicSubscriptionIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultOrg     *datastore.Organisation
	DefaultProject *datastore.Project
	APIKey         string
}

func (s *PublicSubscriptionIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicSubscriptionIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)
	s.DefaultOrg = org

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, org.UID)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, err = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")
	require.NoError(s.T(), err)

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)

	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicSubscriptionIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription() {
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	body := serialize(`{
		"name": "sub-1",
		"type": "incoming",
		"app_id": "%s",
		"project_id": "%s",
		"endpoint_id": "%s",
		"alert_config": {
			"threshold": "1h",
			"count": 10
		},
		"retry_config": {
			"type": "linear",
			"retry_count": 2,
			"duration": "10s",
			"interval_seconds": 10
		},
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		},
		"rate_limit_config": {
			"count": 100,
			"duration": 5
		},
		"disable_endpoint": true
	}`, endpoint.UID, s.DefaultProject.UID, endpoint.UID)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusCreated, w.Code)

	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), s.DefaultProject.UID, subscription.UID)
	require.NoError(s.T(), err)

	require.NotEmpty(s.T(), subscription.UID)
	require.Equal(s.T(), dbSub.Name, subscription.Name)
	require.Equal(s.T(), len(dbSub.FilterConfig.EventTypes), len(subscription.FilterConfig.EventTypes))
	require.Equal(s.T(), dbSub.RateLimitConfig.Count, subscription.RateLimitConfig.Count)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_TestSubscriptionFunction_RequiresEnabledProject() {
	originalLicenser := s.ConvoyApp.A.Licenser
	s.ConvoyApp.A.Licenser = projectDisabledLicenser{Licenser: originalLicenser, disabledProjectID: s.DefaultProject.UID}
	defer func() { s.ConvoyApp.A.Licenser = originalLicenser }()

	body := serialize(`{
		"function": "function transform(payload) { return payload; }",
		"payload": {"name": "test"}
	}`)
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/test_function", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	s.Router.ServeHTTP(w, req)

	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription_IncomingProject() {
	project, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "test_project", s.DefaultOrg.UID, datastore.IncomingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: project.UID,
	}

	_, apiKey, _ := testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")

	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, project, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	source, _ := testdb.SeedSource(s.ConvoyApp.A.DB, project, ulid.Make().String(), "", "", nil, "", "")
	body := serialize(`{
		"name": "sub-1",
		"type": "incoming",
		"app_id": "%s",
        "source_id":"%s",
		"project_id": "%s",
		"endpoint_id": "%s",
		"alert_config": {
			"threshold": "1h",
			"count": 10
		},
		"retry_config": {
			"type": "linear",
			"retry_count": 2,
			"duration": "10s"
		},
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		},
		"rate_limit_config": {
			"count": 100,
			"duration": 5
		}
	}`, endpoint.UID, source.UID, project.UID, endpoint.UID)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", project.UID)
	req := createRequest(http.MethodPost, url, apiKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusCreated, w.Code)

	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), project.UID, subscription.UID)
	require.NoError(s.T(), err)

	require.NotEmpty(s.T(), subscription.UID)
	require.Equal(s.T(), dbSub.Name, subscription.Name)
	require.Equal(s.T(), len(dbSub.FilterConfig.EventTypes), len(subscription.FilterConfig.EventTypes))
	require.Equal(s.T(), dbSub.RateLimitConfig.Count, subscription.RateLimitConfig.Count)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription_AppNotFound() {
	endpoint, _ := testdb.SeedEndpoint(s.ConvoyApp.A.DB, &datastore.Project{UID: ulid.Make().String()}, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	body := serialize(`{
		"name": "sub-1",
		"type": "incoming",
		"app_id": "%s",
		"endpoint_id": "%s",
		"alert_config": {
			"threshold": "1h",
			"count": 10
		},
		"retry_config": {
			"type": "linear",
			"retry_count": 2,
			"interval_seconds": 10
		},
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		}
	}`, ulid.Make().String(), endpoint.UID)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription_EndpointNotFound() {
	body := serialize(`{
		"name": "sub-1",
		"type": "incoming",
		"app_id": "%s",
		"project_id": "%s",
		"endpoint_id": "%s",
		"alert_config": {
			"threshold": "1h",
			"count": 10
		},
		"retry_config": {
			"type": "linear",
			"retry_count": 2,
			"interval_seconds": 10
		},
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		}
	}`, ulid.Make().String(), s.DefaultProject.UID, ulid.Make().String())

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription_InvalidBody() {
	body := serialize(`{
		"name": "sub-1",
		"type": "incoming",
		"alert_config": {
			"threshold": "1h",
			"count": 10
		},
		"retry_config": {
			"type": "linear",
			"retry_count": 2,
			"interval_seconds": 10
		},
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		}
	}`)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusBadRequest, w.Code)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_GetOneSubscription_SubscriptionNotFound() {
	subscriptionId := "123"

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusNotFound, w.Code)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_GetOneSubscription_OutgoingProject_ValidSubscription() {
	subscriptionId := ulid.Make().String()

	project := s.DefaultProject

	// Just Before
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, project, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	source, err := testdb.SeedSource(s.ConvoyApp.A.DB, project, ulid.Make().String(), "", "", nil, "", "")
	require.NoError(s.T(), err)

	_, err = testdb.SeedSubscription(s.ConvoyApp.A.DB, project, subscriptionId, project.Type, source, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, nil)
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), project.UID, subscriptionId)
	require.NoError(s.T(), err)
	require.Equal(s.T(), subscription.UID, dbSub.UID)
	require.Equal(s.T(), subscription.Endpoint.UID, dbSub.EndpointID)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_GetOneSubscription_IncomingProject_ValidSubscription() {
	subscriptionId := ulid.Make().String()

	project, err := testdb.SeedProject(s.ConvoyApp.A.DB, ulid.Make().String(), "test-project", s.DefaultOrg.UID, datastore.IncomingProject, &datastore.DefaultProjectConfig)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: project.UID,
	}

	_, apiKey, err := testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")
	require.NoError(s.T(), err)

	// Just Before
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, project, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	source, err := testdb.SeedSource(s.ConvoyApp.A.DB, project, ulid.Make().String(), "", "", nil, "", "")
	require.NoError(s.T(), err)

	_, err = testdb.SeedSubscription(s.ConvoyApp.A.DB, project, subscriptionId, "incoming", source, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, nil)
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", project.UID, subscriptionId)
	req := createRequest(http.MethodGet, url, apiKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), project.UID, subscriptionId)
	require.NoError(s.T(), err)
	require.Equal(s.T(), subscription.UID, dbSub.UID)
	require.Equal(s.T(), subscription.Source.UID, dbSub.SourceID)
	require.Equal(s.T(), subscription.Endpoint.UID, dbSub.EndpointID)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_GetSubscriptions_ValidSubscriptions() {
	r := rand.New(rand.NewSource(time.Now().Unix()))
	totalSubs := r.Intn(10)

	for i := 0; i < totalSubs; i++ {
		// Just Before
		endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
		require.NoError(s.T(), err)
		source, err := testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", nil, "", "")
		require.NoError(s.T(), err)

		_, err = testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), datastore.OutgoingProject, source, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, nil)
		require.NoError(s.T(), err)
	}
	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert
	var resp pagedResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), totalSubs, len(resp.Content.([]interface{})))
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_DeleteSubscription() {
	subscriptionId := ulid.Make().String()

	// Just Before
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	source, err := testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", nil, "", "")
	require.NoError(s.T(), err)

	_, err = testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, subscriptionId, datastore.OutgoingProject, source, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, nil)
	require.NoError(s.T(), err)

	// Arrange Request.
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	req := createRequest(http.MethodDelete, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), http.StatusOK, w.Code)

	// Deep Assert.
	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	_, err = subRepo.FindSubscriptionByID(context.Background(), s.DefaultProject.UID, subscriptionId)
	require.ErrorIs(s.T(), err, datastore.ErrSubscriptionNotFound)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_UpdateSubscription() {
	subscriptionId := ulid.Make().String()

	// Just Before
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "endpoint", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	source, err := testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", nil, "", "")
	require.NoError(s.T(), err)

	_, err = testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, subscriptionId, datastore.OutgoingProject, source, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, nil)
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	body := serialize(`{
		"alert_config": {
			"threshold": "1h",
			"count": 10
		},
		"retry_config": {
			"type": "linear",
			"retry_count": 3,
			"duration": "2s"
		},
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		},
		"disable_endpoint": false
	}`)

	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	s.T().Logf("%+v\n", w.Body.String())

	// Assert
	require.Equal(s.T(), http.StatusAccepted, w.Code)

	// Deep Asset
	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), s.DefaultProject.UID, subscriptionId)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, len(dbSub.FilterConfig.EventTypes))
	require.Equal(s.T(), "1h", dbSub.AlertConfig.Threshold)
	require.Equal(s.T(), subscription.RetryConfig.Duration, dbSub.RetryConfig.Duration)
}

// matchPathSubRepo builds the subscription repository the dataplane worker reads
// through, so these tests observe exactly the cache entry event routing depends on.
func (s *PublicSubscriptionIntegrationTestSuite) matchPathSubRepo() datastore.SubscriptionRepository {
	lo := log.New("convoy", log.LevelError)
	return cached.NewCachedSubscriptionRepository(
		subscriptions.New(lo, s.ConvoyApp.A.DB),
		s.ConvoyApp.A.Cache,
		cached.DefaultSubscriptionTTL,
		lo,
	)
}

// seedSubscriptionWithWarmCache seeds one subscription on a fresh endpoint and
// warms "subs_by_endpoint:<project>:<endpoint>", the list the worker matches on.
func (s *PublicSubscriptionIntegrationTestSuite) seedSubscriptionWithWarmCache(subscriptionID string) (*datastore.Endpoint, datastore.SubscriptionRepository) {
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "endpoint", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	source, err := testdb.SeedSource(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(), "", "", nil, "", "")
	require.NoError(s.T(), err)

	_, err = testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, subscriptionID, datastore.OutgoingProject, source, endpoint, &datastore.RetryConfiguration{}, &datastore.AlertConfiguration{}, nil)
	require.NoError(s.T(), err)

	matchRepo := s.matchPathSubRepo()
	warmed, err := matchRepo.FindSubscriptionsByEndpointID(context.Background(), s.DefaultProject.UID, endpoint.UID)
	require.NoError(s.T(), err)
	require.Len(s.T(), warmed, 1)
	require.ElementsMatch(s.T(), []string{"*"}, warmed[0].FilterConfig.EventTypes)

	return endpoint, matchRepo
}

// Regression: an API or dashboard edit must invalidate the match-path list.
// While the handlers held the raw repository the cached repository's invalidation
// never ran in production, so the worker kept routing on the pre-edit event types
// until the TTL expired.
func (s *PublicSubscriptionIntegrationTestSuite) Test_UpdateSubscription_InvalidatesMatchPathCache() {
	subscriptionId := ulid.Make().String()
	endpoint, matchRepo := s.seedSubscriptionWithWarmCache(subscriptionId)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	body := serialize(`{
		"filter_config": {
			"event_types": [
				"user.created",
				"user.updated"
			]
		}
	}`)

	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusAccepted, w.Code, w.Body.String())

	refreshed, err := matchRepo.FindSubscriptionsByEndpointID(context.Background(), s.DefaultProject.UID, endpoint.UID)
	require.NoError(s.T(), err)
	require.Len(s.T(), refreshed, 1)
	require.ElementsMatch(s.T(), []string{"user.created", "user.updated"}, refreshed[0].FilterConfig.EventTypes,
		"match path must see the updated event types, not the cached list")
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_DeleteSubscription_InvalidatesMatchPathCache() {
	subscriptionId := ulid.Make().String()
	endpoint, matchRepo := s.seedSubscriptionWithWarmCache(subscriptionId)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	req := createRequest(http.MethodDelete, url, s.APIKey, nil)
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusOK, w.Code, w.Body.String())

	refreshed, err := matchRepo.FindSubscriptionsByEndpointID(context.Background(), s.DefaultProject.UID, endpoint.UID)
	require.NoError(s.T(), err)
	require.Empty(s.T(), refreshed, "match path must not keep routing to a deleted subscription")
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription_InvalidatesMatchPathCache() {
	seededID := ulid.Make().String()
	endpoint, matchRepo := s.seedSubscriptionWithWarmCache(seededID)

	// Outgoing projects allow one subscription per endpoint, so free the endpoint
	// through the raw repository. The warmed entry still holds the seeded
	// subscription, which is exactly the stale list the create must invalidate.
	rawRepo := subscriptions.New(log.New("convoy", log.LevelError), s.ConvoyApp.A.DB)
	require.NoError(s.T(), rawRepo.DeleteSubscription(context.Background(), s.DefaultProject.UID, &datastore.Subscription{UID: seededID}))

	body := serialize(`{
		"name": "sub-2",
		"type": "outgoing",
		"project_id": "%s",
		"endpoint_id": "%s",
		"filter_config": {
			"event_types": ["user.created"]
		}
	}`, s.DefaultProject.UID, endpoint.UID)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusCreated, w.Code, w.Body.String())

	refreshed, err := matchRepo.FindSubscriptionsByEndpointID(context.Background(), s.DefaultProject.UID, endpoint.UID)
	require.NoError(s.T(), err)
	require.Len(s.T(), refreshed, 1)
	require.Equal(s.T(), "sub-2", refreshed[0].Name, "match path must see the newly created subscription")
	require.ElementsMatch(s.T(), []string{"user.created"}, refreshed[0].FilterConfig.EventTypes)
}

// Guards the read-your-writes side of the wiring. Only the match-path lookup is
// cached, so the API's own reads must still answer from the database even while a
// stale match-path entry exists for the same endpoint.
func (s *PublicSubscriptionIntegrationTestSuite) Test_GetSubscription_ReadsAreNotServedFromCache() {
	subscriptionId := ulid.Make().String()
	endpoint, _ := s.seedSubscriptionWithWarmCache(subscriptionId)

	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, subscriptionId)
	body := serialize(`{
		"name": "renamed-subscription",
		"filter_config": {
			"event_types": ["user.created"]
		}
	}`)

	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()
	s.Router.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusAccepted, w.Code, w.Body.String())

	// Re-warm the match-path entry so a cached list exists for this endpoint again.
	_, err := s.matchPathSubRepo().FindSubscriptionsByEndpointID(context.Background(), s.DefaultProject.UID, endpoint.UID)
	require.NoError(s.T(), err)

	req = createRequest(http.MethodGet, url, s.APIKey, nil)
	w = httptest.NewRecorder()
	s.Router.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusOK, w.Code, w.Body.String())

	var fetched *datastore.Subscription
	parseResponse(s.T(), w.Result(), &fetched)
	require.Equal(s.T(), "renamed-subscription", fetched.Name)
	require.ElementsMatch(s.T(), []string{"user.created"}, fetched.FilterConfig.EventTypes)

	listURL := fmt.Sprintf("/api/v1/projects/%s/subscriptions?endpointId=%s", s.DefaultProject.UID, endpoint.UID)
	req = createRequest(http.MethodGet, listURL, s.APIKey, nil)
	w = httptest.NewRecorder()
	s.Router.ServeHTTP(w, req)
	require.Equal(s.T(), http.StatusOK, w.Code, w.Body.String())
	require.Contains(s.T(), w.Body.String(), "renamed-subscription")
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_CreateSubscription_CreatesEventTypes() {
	// Arrange
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusCreated

	// Just Before
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	body := serialize(`{
        "name": "test-sub",
        "type": "incoming",
        "project_id": "%s",
        "endpoint_id": "%s",
        "filter_config": {
            "event_types": [
                "user.created",
                "user.updated"
            ]
        }
    }`, s.DefaultProject.UID, endpoint.UID)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions", s.DefaultProject.UID)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert
	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	// Verify subscription was created
	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), s.DefaultProject.UID, subscription.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, len(dbSub.FilterConfig.EventTypes))

	// Verify event types were created
	query := `SELECT COUNT(*) FROM convoy.event_types
              WHERE project_id = $1 AND name IN ('user.created', 'user.updated')`
	var count int
	err = s.ConvoyApp.A.DB.GetDB().QueryRowxContext(context.Background(), query, s.DefaultProject.UID).Scan(&count)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, count)
}

func (s *PublicSubscriptionIntegrationTestSuite) Test_UpdateSubscription_CreatesNewEventTypes() {
	// Arrange
	endpointID := ulid.Make().String()
	expectedStatusCode := http.StatusAccepted

	// Just Before
	endpoint, err := testdb.SeedEndpoint(s.ConvoyApp.A.DB, s.DefaultProject, endpointID, "", "", false, datastore.ActiveEndpointStatus)
	require.NoError(s.T(), err)

	// Create initial subscription
	sub, err := testdb.SeedSubscription(s.ConvoyApp.A.DB, s.DefaultProject, ulid.Make().String(),
		datastore.OutgoingProject, &datastore.Source{}, endpoint,
		&datastore.RetryConfiguration{}, &datastore.AlertConfiguration{},
		&datastore.FilterConfiguration{
			EventTypes: []string{"initial.event"},
		})
	require.NoError(s.T(), err)

	body := serialize(`{
        "name": "test-sub",
        "filter_config": {
            "event_types": [
                "user.deleted",
                "user.churned"
            ]
        }
    }`)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/subscriptions/%s", s.DefaultProject.UID, sub.UID)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act
	s.Router.ServeHTTP(w, req)

	// Assert
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert
	var subscription *datastore.Subscription
	parseResponse(s.T(), w.Result(), &subscription)

	// Verify subscription was updated
	subRepo := subscriptions.New(log.New("convoy", log.LevelInfo), s.ConvoyApp.A.DB)
	dbSub, err := subRepo.FindSubscriptionByID(context.Background(), s.DefaultProject.UID, subscription.UID)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, len(dbSub.FilterConfig.EventTypes))

	// Verify new event types were created
	query := `SELECT COUNT(*) FROM convoy.event_types WHERE project_id = $1 AND name IN ('user.deleted', 'user.churned')`
	var count int
	err = s.ConvoyApp.A.DB.GetDB().QueryRowxContext(context.Background(), query, s.DefaultProject.UID).Scan(&count)
	require.NoError(s.T(), err)
	require.Equal(s.T(), 2, count)
}

func TestPublicSubscriptionIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicSubscriptionIntegrationTestSuite))
}

type PublicMetaEventIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultOrg     *datastore.Organisation
	DefaultProject *datastore.Project
	APIKey         string
}

func (s *PublicMetaEventIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicMetaEventIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)
	s.DefaultOrg = org

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, org.UID)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, err = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")
	require.NoError(s.T(), err)

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(s.T(), err)

	apiRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)

	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicMetaEventIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicMetaEventIntegrationTestSuite) Test_GetMetaEventsPaged() {
	expectedStatusCode := http.StatusOK

	// Just Before.
	m1, err := testdb.SeedMetaEvent(s.ConvoyApp.A.DB, s.DefaultProject)
	require.NoError(s.T(), err)

	m2, err := testdb.SeedMetaEvent(s.ConvoyApp.A.DB, s.DefaultProject)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/meta-events", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respEvents []datastore.MetaEvent
	resp := pagedResponse{Content: &respEvents}
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), 2, len(respEvents))

	v := []string{m1.UID, m2.UID}
	for i := range respEvents {
		require.Contains(s.T(), v, respEvents[i].UID)
	}
}

func (s *PublicMetaEventIntegrationTestSuite) Test_GetMetaEvent_Valid_MetaEvent() {
	expectedStatusCode := http.StatusOK

	// Just Before.
	metaEvent, err := testdb.SeedMetaEvent(s.ConvoyApp.A.DB, s.DefaultProject)
	require.NoError(s.T(), err)

	url := fmt.Sprintf("/api/v1/projects/%s/meta-events/%s", s.DefaultProject.UID, metaEvent.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var respMetaEvent datastore.MetaEvent
	parseResponse(s.T(), w.Result(), &respMetaEvent)
	require.Equal(s.T(), metaEvent.UID, respMetaEvent.UID)
}

func TestPublicMetaEventIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicMetaEventIntegrationTestSuite))
}

type PublicEventTypeIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultOrg     *datastore.Organisation
	DefaultProject *datastore.Project
	APIKey         string
}

func (s *PublicEventTypeIntegrationTestSuite) SetupSuite() {
	s.ConvoyApp = buildServer(s.T())
	s.Router = s.ConvoyApp.BuildControlPlaneRoutes()
}

func (s *PublicEventTypeIntegrationTestSuite) SetupTest() {

	user, err := testdb.SeedDefaultUser(s.ConvoyApp.A.DB)
	require.NoError(s.T(), err)

	org, err := testdb.SeedDefaultOrganisation(s.ConvoyApp.A.DB, user)
	require.NoError(s.T(), err)
	s.DefaultOrg = org

	// Setup Default Project.
	s.DefaultProject, err = testdb.SeedDefaultProject(s.ConvoyApp.A.DB, org.UID)
	require.NoError(s.T(), err)

	// Seed Auth
	role := auth.Role{
		Type:    auth.RoleProjectAdmin,
		Project: s.DefaultProject.UID,
	}

	_, s.APIKey, _ = testdb.SeedAPIKey(s.ConvoyApp.A.DB, role, "", "test", "", "")

	// Initialize realm chain
	apiKeyRepo := api_keys.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	userRepo := users.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(s.ConvoyApp.A.Logger, s.ConvoyApp.A.DB)
	initRealmChain(s.T(), apiKeyRepo, userRepo, portalLinkRepo, s.ConvoyApp.A.Cache)
}

func (s *PublicEventTypeIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (s *PublicEventTypeIntegrationTestSuite) Test_GetEventTypes() {
	expectedStatusCode := http.StatusOK

	url := fmt.Sprintf("/api/v1/projects/%s/event-types", s.DefaultProject.UID)
	req := createRequest(http.MethodGet, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	eventTypeId := ulid.Make().String()
	// Just Before: Create an event type to update
	_, err := testdb.SeedEventType(s.ConvoyApp.A.DB, s.DefaultProject.UID, eventTypeId, "Initial Name", "Initial Description", "Initial Category")
	require.NoError(s.T(), err)

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp []models.EventTypeResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.NotEmpty(s.T(), resp)
}

func (s *PublicEventTypeIntegrationTestSuite) Test_CreateEventType() {
	expectedStatusCode := http.StatusCreated
	eventTypeName := "Test Event Type"

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/event-types", s.DefaultProject.UID)
	body := serialize(`{
		"name": "%s",
		"category": "Test Category",
		"description": "Test Description"
	}`, eventTypeName)
	req := createRequest(http.MethodPost, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp models.EventTypeResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), eventTypeName, resp.Name)
}

func (s *PublicEventTypeIntegrationTestSuite) Test_UpdateEventType() {
	expectedStatusCode := http.StatusAccepted
	eventTypeId := ulid.Make().String()

	// Just Before: Create an event type to update
	_, err := testdb.SeedEventType(s.ConvoyApp.A.DB, s.DefaultProject.UID, eventTypeId, "Initial Name", "Initial Description", "Initial Category")
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/event-types/%s", s.DefaultProject.UID, eventTypeId)
	body := serialize(`{
		"name": "Updated Event Type",
		"description": "Updated Description",
		"category": "Updated Category"
	}`)
	req := createRequest(http.MethodPut, url, s.APIKey, body)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp models.EventTypeResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), "Updated Category", resp.Category)
	require.Equal(s.T(), "Updated Description", resp.Description)

	// Name should not change
	require.Equal(s.T(), "Initial Name", resp.Name)
}

func (s *PublicEventTypeIntegrationTestSuite) Test_DeprecateEventType() {
	expectedStatusCode := http.StatusOK
	eventTypeId := ulid.Make().String()

	// Just Before: Create an event type to deprecate
	_, err := testdb.SeedEventType(s.ConvoyApp.A.DB, s.DefaultProject.UID, eventTypeId, "Deprecate Me", "Description", "Category")
	require.NoError(s.T(), err)

	// Arrange Request
	url := fmt.Sprintf("/api/v1/projects/%s/event-types/%s/deprecate", s.DefaultProject.UID, eventTypeId)
	req := createRequest(http.MethodPost, url, s.APIKey, nil)
	w := httptest.NewRecorder()

	// Act.
	s.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(s.T(), expectedStatusCode, w.Code)

	// Deep Assert.
	var resp models.EventTypeResponse
	parseResponse(s.T(), w.Result(), &resp)
	require.Equal(s.T(), eventTypeId, resp.UID)
	require.NotNil(s.T(), resp.DeprecatedAt)
	require.True(s.T(), resp.DeprecatedAt.Valid)
}

func TestPublicEventTypeIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(PublicEventTypeIntegrationTestSuite))
}
