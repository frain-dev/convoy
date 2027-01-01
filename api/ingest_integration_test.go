package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/api/testdb"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/database"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/internal/api_keys"
	"github.com/frain-dev/convoy/internal/pkg/metrics"
	"github.com/frain-dev/convoy/internal/portal_links"
	"github.com/frain-dev/convoy/internal/sources"
	"github.com/frain-dev/convoy/internal/users"
	"github.com/frain-dev/convoy/mocks"
)

type IngestIntegrationTestSuite struct {
	suite.Suite
	DB             database.Database
	Router         http.Handler
	ConvoyApp      *ApplicationHandler
	DefaultProject *datastore.Project
}

func (i *IngestIntegrationTestSuite) SetupSuite() {
	i.ConvoyApp = buildServer(i.T())
	i.Router = i.ConvoyApp.BuildControlPlaneRoutes()
}

func (i *IngestIntegrationTestSuite) SetupTest() {
	user, err := testdb.SeedDefaultUser(i.ConvoyApp.A.DB)
	require.NoError(i.T(), err)

	org, err := testdb.SeedDefaultOrganisation(i.ConvoyApp.A.DB, user)
	require.NoError(i.T(), err)

	// Setup Default Project.
	i.DefaultProject, err = testdb.SeedDefaultProject(i.ConvoyApp.A.DB, org.UID)
	require.NoError(i.T(), err)

	// Setup Config.
	err = config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
	require.NoError(i.T(), err)

	apiRepo := api_keys.New(i.ConvoyApp.A.Logger, i.ConvoyApp.A.DB)
	userRepo := users.New(i.ConvoyApp.A.Logger, i.ConvoyApp.A.DB)
	portalLinkRepo := portal_links.New(i.ConvoyApp.A.Logger, i.ConvoyApp.A.DB)
	initRealmChain(i.T(), apiRepo, userRepo, portalLinkRepo, i.ConvoyApp.A.Cache)
}

func (i *IngestIntegrationTestSuite) TearDownTest() {
	metrics.Reset()
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_BadMaskID() {
	maskID := "12345"
	expectedStatusCode := http.StatusNotFound

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", nil)
	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_NotHTTPSource() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusBadRequest

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.HMacVerifier,
		HMac: &datastore.HMac{
			Header:   "X-Convoy-Signature",
			Hash:     "SHA512",
			Secret:   "Convoy",
			Encoding: "hex",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "non-http", v, "", "")

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", nil)
	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_GoodHmac() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.HMacVerifier,
		HMac: &datastore.HMac{
			Header:   "X-Convoy-Signature",
			Hash:     "SHA512",
			Secret:   "Convoy",
			Encoding: "hex",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)
	auth := "4471d491560781f633f3e53fb68574084adf5b803de16e12c88d49e74e" +
		"13bcafa5ddad1247dffa71479ebd7a800c8af16f6f90a1be5a946140308bac4bd60260"

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.Header.Add("X-Convoy-Signature", auth)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

// /ingest carries the fail open policy: with the limiter backend down the event
// still lands. Rejecting here destroys a customer event, since the sender is a
// third party that will not replay it.
func (i *IngestIntegrationTestSuite) Test_IngestEvent_LimiterBackendFailureFailsOpen() {
	originalRate := i.ConvoyApp.A.Rate
	i.ConvoyApp.A.Rate = failingRateLimiter{}
	defer func() { i.ConvoyApp.A.Rate = originalRate }()

	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.HMacVerifier,
		HMac: &datastore.HMac{
			Header:   "X-Convoy-Signature",
			Hash:     "SHA512",
			Secret:   "Convoy",
			Encoding: "hex",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)
	auth := "4471d491560781f633f3e53fb68574084adf5b803de16e12c88d49e74e" +
		"13bcafa5ddad1247dffa71479ebd7a800c8af16f6f90a1be5a946140308bac4bd60260"

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.Header.Add("X-Convoy-Signature", auth)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), http.StatusOK, w.Code)
}

// Fail open covers backend failures only, so /ingest is still rate limited.
func (i *IngestIntegrationTestSuite) Test_IngestEvent_GenuineLimitHitIsRejected() {
	originalRate := i.ConvoyApp.A.Rate
	i.ConvoyApp.A.Rate = rejectingRateLimiter{}
	defer func() { i.ConvoyApp.A.Rate = originalRate }()

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", ulid.Make().String())
	req := createRequest(http.MethodPost, url, "", nil)
	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), http.StatusTooManyRequests, w.Code)
	require.Equal(i.T(), "1", w.Header().Get("Retry-After"))
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_BadHmac() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusBadRequest

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.HMacVerifier,
		HMac: &datastore.HMac{
			Header:   "X-Convoy-Signature",
			Hash:     "SHA512",
			Secret:   "Convoy",
			Encoding: "hex",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)
	auth := "hash with characters outside the hex range"

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.Header.Add("X-Convoy-Signature", auth)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_GoodAPIKey() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.APIKeyVerifier,
		ApiKey: &datastore.ApiKey{
			HeaderName:  "X-Convoy-Signature",
			HeaderValue: "Convoy",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)
	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.Header.Add("X-Convoy-Signature", "Convoy")

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_BadAPIKey() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusBadRequest

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.APIKeyVerifier,
		ApiKey: &datastore.ApiKey{
			HeaderName:  "X-Convoy-Signature",
			HeaderValue: "Convoy",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)
	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.Header.Add("X-Convoy-Signature", "Convoy X")

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_GoodBasicAuth() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.BasicAuthVerifier,
		BasicAuth: &datastore.BasicAuth{
			UserName: "Convoy",
			Password: "Convoy",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.SetBasicAuth("Convoy", "Convoy")

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_BadBasicAuth() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusBadRequest

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.BasicAuthVerifier,
		BasicAuth: &datastore.BasicAuth{
			UserName: "Convoy",
			Password: "Convoy",
		},
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.SetBasicAuth("Convoy X", "Convoy X")

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_NoopVerifier() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusOK
	resp := "[accepted]"
	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.NoopVerifier,
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, resp, "")

	body := serialize(`{ "name": "convoy" }`)

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
	require.Equal(i.T(), w.Body.String(), resp)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_NoopVerifier_EmptyRequestBody() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusOK

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.NoopVerifier,
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(``)

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)

	var response map[string]interface{}
	err := json.NewDecoder(w.Body).Decode(&response)
	require.NoError(i.T(), err)

	// Check the length of the request body
	require.Equal(i.T(), float64(2), response["data"].(float64))
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_UnknownVerifierRejected() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()
	expectedStatusCode := http.StatusBadRequest

	// A source with an unknown verifier type (e.g. a stale config after a
	// verifier is renamed/removed) must fail closed, never fall back to
	// accepting unverified events. An empty type never reaches the handler:
	// the sources read layer canonicalizes it to the explicit noop verifier.
	v := &datastore.VerifierConfig{
		Type: datastore.VerifierType("unknown-verifier"),
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy" }`)

	// Arrange Request.
	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), expectedStatusCode, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_GithubProviderMissingHMACDoesNotPanic() {
	// Provider presets previously dereferenced Verifier.HMac unconditionally.
	// A github source whose verifier row is missing (read layer → noop) must
	// return 400, not 500/panic.
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()

	v := &datastore.VerifierConfig{Type: datastore.NoopVerifier}
	source, err := testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")
	require.NoError(i.T(), err)

	source.Provider = datastore.GithubSourceProvider
	require.NoError(i.T(), sources.New(i.ConvoyApp.A.Logger, i.ConvoyApp.A.DB).UpdateSource(
		context.Background(), i.DefaultProject.UID, source,
	))

	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", serialize(`{ "name": "convoy" }`))
	w := httptest.NewRecorder()

	require.NotPanics(i.T(), func() {
		i.Router.ServeHTTP(w, req)
	})
	require.Equal(i.T(), http.StatusBadRequest, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_WriteToQueueFailed() {
	q := mocks.NewMockQueuer(gomock.NewController(i.T()))
	q.EXPECT().Write(gomock.Any(), convoy.CreateEventProcessor, convoy.CreateEventQueue, gomock.Any()).
		Return(errors.New("queue down"))

	originalQueue := i.ConvoyApp.A.Queue
	i.ConvoyApp.A.Queue = q
	defer func() { i.ConvoyApp.A.Queue = originalQueue }()

	maskID := ulid.Make().String()

	// Just Before
	v := &datastore.VerifierConfig{Type: datastore.NoopVerifier}
	_, err := testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, ulid.Make().String(), maskID, "", v, "", "")
	require.NoError(i.T(), err)

	// Arrange Request.
	req := createRequest(http.MethodPost, fmt.Sprintf("/ingest/%s", maskID), "", serialize(`{ "name": "convoy" }`))
	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), http.StatusInternalServerError, w.Code)
	require.NotContains(i.T(), w.Body.String(), "queue down")
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_PayloadExceedsConfiguredPayloadSize() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()

	// Just Before
	v := &datastore.VerifierConfig{
		Type: datastore.NoopVerifier,
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	url := fmt.Sprintf("/ingest/%s", maskID)
	body := serialize(`{ "payload": %s }`, strings.Repeat("abcdef", 100))
	req := createRequest(http.MethodPost, url, "", body)

	w := httptest.NewRecorder()

	// Act.
	i.Router.ServeHTTP(w, req)

	// Assert.
	require.Equal(i.T(), http.StatusRequestEntityTooLarge, w.Code)
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_MalformedJSONPayload() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()

	v := &datastore.VerifierConfig{
		Type: datastore.NoopVerifier,
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`{ "name": "convoy"`)

	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)

	w := httptest.NewRecorder()

	i.Router.ServeHTTP(w, req)

	require.Equal(i.T(), http.StatusBadRequest, w.Code)
	require.Contains(i.T(), w.Body.String(), "Invalid JSON payload")
}

func (i *IngestIntegrationTestSuite) Test_IngestEvent_NonJSONPayloadStillAccepted() {
	maskID := ulid.Make().String()
	sourceID := ulid.Make().String()

	v := &datastore.VerifierConfig{
		Type: datastore.NoopVerifier,
	}
	_, _ = testdb.SeedSource(i.ConvoyApp.A.DB, i.DefaultProject, sourceID, maskID, "", v, "", "")

	body := serialize(`not-json`)

	url := fmt.Sprintf("/ingest/%s", maskID)
	req := createRequest(http.MethodPost, url, "", body)
	req.Header.Set("Content-Type", "text/plain")

	w := httptest.NewRecorder()

	i.Router.ServeHTTP(w, req)

	require.Equal(i.T(), http.StatusOK, w.Code)
}

func TestIngestIntegrationTestSuite(t *testing.T) {
	suite.Run(t, new(IngestIntegrationTestSuite))
}
