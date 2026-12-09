package net

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jarcoal/httpmock"
	"github.com/stealthrocket/netjail"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/internal/pkg/fflag"
	"github.com/frain-dev/convoy/internal/pkg/license"
	"github.com/frain-dev/convoy/mocks"
	"github.com/frain-dev/convoy/pkg/constants"
	"github.com/frain-dev/convoy/pkg/httpheader"
	log "github.com/frain-dev/convoy/pkg/logger"
)

var successBody = []byte("received webhook successfully")

func TestDispatcher_Ping(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLicenser := mocks.NewMockLicenser(ctrl)
	fflag := fflag.NewFFlag([]string{})

	// Setup default mocks
	mockLicenser.EXPECT().IpRules().Return(false).AnyTimes()

	// Test cases
	tests := []struct {
		name          string
		endpoint      string
		contentType   string
		serverHandler http.HandlerFunc
		expectedError bool
	}{
		{
			name:        "HEAD method succeeds",
			endpoint:    "/test",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "HEAD" {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			},
			expectedError: false,
		},
		{
			name:        "GET method succeeds after HEAD fails",
			endpoint:    "/test",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			},
			expectedError: false,
		},
		{
			name:        "POST method succeeds with JSON content type",
			endpoint:    "/test",
			contentType: constants.ContentTypeJSON,
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.Header.Get("Content-Type") == constants.ContentTypeJSON {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			},
			expectedError: false,
		},
		{
			name:        "POST method succeeds with form content type",
			endpoint:    "/test",
			contentType: constants.ContentTypeFormURLEncoded,
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.Header.Get("Content-Type") == constants.ContentTypeFormURLEncoded {
					w.WriteHeader(http.StatusOK)
				} else {
					w.WriteHeader(http.StatusMethodNotAllowed)
				}
			},
			expectedError: false,
		},
		{
			name:        "All methods fail",
			endpoint:    "/test",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create test server
			server := httptest.NewServer(tt.serverHandler)
			defer server.Close()

			// Create dispatcher
			dispatcher, err := NewDispatcher(mockLicenser, fflag, LoggerOption(log.New("convoy", log.LevelInfo)))
			require.NoError(t, err)

			// Test ping
			ctx := context.Background()
			err = dispatcher.Ping(ctx, PingOptions{
				Endpoint:          server.URL + tt.endpoint,
				Timeout:           5 * time.Second,
				ContentType:       tt.contentType,
				MtlsCert:          nil,
				OAuth2TokenGetter: nil,
			})

			if tt.expectedError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDispatcher_tryPingMethod(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLicenser := mocks.NewMockLicenser(ctrl)
	fflag := fflag.NewFFlag([]string{})

	// Setup default mocks
	mockLicenser.EXPECT().IpRules().Return(false).AnyTimes()

	dispatcher, err := NewDispatcher(mockLicenser, fflag, LoggerOption(log.New("convoy", log.LevelInfo)))
	require.NoError(t, err)

	tests := []struct {
		name           string
		method         string
		contentType    string
		serverHandler  http.HandlerFunc
		expectedError  bool
		expectedStatus int
	}{
		{
			name:        "HEAD method succeeds",
			method:      "HEAD",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "HEAD", r.Method)
				w.WriteHeader(http.StatusOK)
			},
			expectedError: false,
		},
		{
			name:        "GET method succeeds",
			method:      "GET",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "GET", r.Method)
				w.WriteHeader(http.StatusOK)
			},
			expectedError: false,
		},
		{
			name:        "POST method with JSON content type",
			method:      "POST",
			contentType: constants.ContentTypeJSON,
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "POST", r.Method)
				require.Equal(t, constants.ContentTypeJSON, r.Header.Get("Content-Type"))
				w.WriteHeader(http.StatusOK)
			},
			expectedError: false,
		},
		{
			name:        "POST method with form content type",
			method:      "POST",
			contentType: constants.ContentTypeFormURLEncoded,
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, "POST", r.Method)
				require.Equal(t, constants.ContentTypeFormURLEncoded, r.Header.Get("Content-Type"))
				w.WriteHeader(http.StatusOK)
			},
			expectedError: false,
		},
		{
			name:        "Method returns 404",
			method:      "GET",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusNotFound)
			},
			expectedError: true,
		},
		{
			name:        "Method returns 500",
			method:      "GET",
			contentType: "",
			serverHandler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusInternalServerError)
			},
			expectedError: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Create test server
			server := httptest.NewServer(tt.serverHandler)
			defer server.Close()

			// Test tryPingMethod
			ctx := context.Background()
			err := dispatcher.tryPingMethod(ctx, PingOptions{
				Endpoint:          server.URL,
				Method:            tt.method,
				ContentType:       tt.contentType,
				MtlsCert:          nil,
				OAuth2TokenGetter: nil,
			})

			if tt.expectedError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestDispatcher_PingWithDefaultMethods(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLicenser := mocks.NewMockLicenser(ctrl)
	fflag := fflag.NewFFlag([]string{})

	// Setup default mocks
	mockLicenser.EXPECT().IpRules().Return(false).AnyTimes()

	dispatcher, err := NewDispatcher(mockLicenser, fflag, LoggerOption(log.New("convoy", log.LevelInfo)))
	require.NoError(t, err)

	// Test with default ping methods (HEAD, GET, POST)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "HEAD" {
			w.WriteHeader(http.StatusOK)
		} else {
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer server.Close()

	ctx := context.Background()
	err = dispatcher.Ping(ctx, PingOptions{
		Endpoint:          server.URL,
		Timeout:           5 * time.Second,
		ContentType:       "",
		MtlsCert:          nil,
		OAuth2TokenGetter: nil,
	})
	require.NoError(t, err) // Should succeed with default methods
}

func TestDispatcher_PingWithOAuth2(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockLicenser := mocks.NewMockLicenser(ctrl)
	fflag := fflag.NewFFlag([]string{})

	// Setup default mocks
	mockLicenser.EXPECT().IpRules().Return(false).AnyTimes()

	dispatcher, err := NewDispatcher(mockLicenser, fflag, LoggerOption(log.New("convoy", log.LevelInfo)))
	require.NoError(t, err)

	// Setup mock OAuth2 token server
	oauth2Server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "POST", r.Method)
		require.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))

		err := r.ParseForm()
		require.NoError(t, err)

		require.Equal(t, "client_credentials", r.Form.Get("grant_type"))
		require.Equal(t, "test-client-id", r.Form.Get("client_id"))
		require.Equal(t, "test-client-secret", r.Form.Get("client_secret"))

		response := map[string]interface{}{
			"access_token": "test-access-token-12345",
			"token_type":   "Bearer",
			"expires_in":   3600,
		}

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(response)
	}))
	defer oauth2Server.Close()

	// Setup mock endpoint server that requires OAuth2 Bearer token
	endpointServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Missing Authorization header"))
			return
		}

		expectedAuth := "Bearer test-access-token-12345"
		if authHeader != expectedAuth {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte("Invalid token"))
			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	}))
	defer endpointServer.Close()

	// Create OAuth2 token getter
	oauth2TokenGetter := func(ctx context.Context) (string, error) {
		// Create a simple HTTP client to fetch token
		req, err := http.NewRequestWithContext(ctx, "POST", oauth2Server.URL, bytes.NewBufferString(
			"grant_type=client_credentials&client_id=test-client-id&client_secret=test-client-secret"))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

		client := &http.Client{Timeout: 5 * time.Second}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return "", fmt.Errorf("token exchange failed with status %d", resp.StatusCode)
		}

		var tokenResp struct {
			AccessToken string `json:"access_token"`
			TokenType   string `json:"token_type"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
			return "", err
		}

		// Return formatted Authorization header (e.g., "Bearer token" or "CustomType token")
		tokenType := tokenResp.TokenType
		if tokenType == "" {
			tokenType = "Bearer" // Default if not provided
		}
		return fmt.Sprintf("%s %s", tokenType, tokenResp.AccessToken), nil
	}

	t.Run("should_succeed_with_oauth2_token", func(t *testing.T) {
		ctx := context.Background()
		err := dispatcher.Ping(ctx, PingOptions{
			Endpoint:          endpointServer.URL,
			Timeout:           5 * time.Second,
			ContentType:       "",
			MtlsCert:          nil,
			OAuth2TokenGetter: oauth2TokenGetter,
		})
		require.NoError(t, err)
	})

	t.Run("should_fail_without_oauth2_token_when_endpoint_requires_it", func(t *testing.T) {
		ctx := context.Background()
		err := dispatcher.Ping(ctx, PingOptions{
			Endpoint:          endpointServer.URL,
			Timeout:           5 * time.Second,
			ContentType:       "",
			MtlsCert:          nil,
			OAuth2TokenGetter: nil,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "status code 401")
	})

	t.Run("should_succeed_without_oauth2_token_when_endpoint_does_not_require_it", func(t *testing.T) {
		// Create a server that doesn't require authentication
		publicServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("OK"))
		}))
		defer publicServer.Close()

		ctx := context.Background()
		err := dispatcher.Ping(ctx, PingOptions{
			Endpoint:          publicServer.URL,
			Timeout:           5 * time.Second,
			ContentType:       "",
			MtlsCert:          nil,
			OAuth2TokenGetter: nil,
		})
		require.NoError(t, err)
	})
}

func TestDispatcher_SendRequest(t *testing.T) {
	client := http.DefaultClient

	buf := make([]byte, config.MaxResponseSize*2)
	configSignature := config.SignatureHeaderProvider(config.DefaultSignatureHeader.String())
	_, _ = rand.Read(buf)
	type args struct {
		endpoint string
		method   string
		jsonData json.RawMessage
		headers  httpheader.HTTPHeader
		project  *datastore.Project
		hmac     string
	}
	tests := []struct {
		name    string
		args    args
		want    *Response
		nFn     func() func()
		wantErr bool
	}{
		{
			name: "should_send_message",
			args: args{
				endpoint: "https://google.com",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("testing").Bytes(),
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "200 OK",
				StatusCode: http.StatusOK,
				Method:     http.MethodPost,
				URL:        nil,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{defaultUserAgent()},
					config.DefaultSignatureHeader.String(): []string{"12345"}, // should equal hmac field above
				},
				ResponseHeader: nil,
				Body:           successBody,
				IP:             "",
				Error:          "",
			},
			nFn: func() func() {
				httpmock.Activate()

				httpmock.RegisterResponder(http.MethodPost, "https://google.com",
					httpmock.NewStringResponder(http.StatusOK, string(successBody)))

				return func() {
					httpmock.DeactivateAndReset()
				}
			},
			wantErr: false,
		},
		{
			name: "should_send_message_with_forwarded_headers",
			args: args{
				endpoint: "https://google.com",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("testing").Bytes(),
				headers: map[string][]string{
					"X-Test-Sig": {"abcdef"},
				},
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "200",
				StatusCode: http.StatusOK,
				Method:     http.MethodPost,
				URL:        nil,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{defaultUserAgent()},
					"X-Test-Sig":                           []string{"abcdef"},
					config.DefaultSignatureHeader.String(): []string{"12345"}, // should equal hmac field above
				},
				ResponseHeader: nil,
				Body:           successBody,
				IP:             "",
				Error:          "",
			},
			nFn: func() func() {
				httpmock.Activate()

				httpmock.RegisterResponder(http.MethodPost, "https://google.com",
					httpmock.NewStringResponder(http.StatusOK, string(successBody)))

				return func() {
					httpmock.DeactivateAndReset()
				}
			},
			wantErr: false,
		},
		{
			name: "should_replace_default_user_agent_when_custom_is_set",
			args: args{
				endpoint: "https://google.com",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("testing").Bytes(),
				headers: map[string][]string{
					"User-Agent": {"PartnerBot/1"},
				},
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "200",
				StatusCode: http.StatusOK,
				Method:     http.MethodPost,
				URL:        nil,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{"PartnerBot/1"},
					config.DefaultSignatureHeader.String(): []string{"12345"},
				},
				ResponseHeader: nil,
				Body:           successBody,
				IP:             "",
				Error:          "",
			},
			nFn: func() func() {
				httpmock.Activate()

				httpmock.RegisterResponder(http.MethodPost, "https://google.com",
					httpmock.NewStringResponder(http.StatusOK, string(successBody)))

				return func() {
					httpmock.DeactivateAndReset()
				}
			},
			wantErr: false,
		},
		{
			name: "should_canonicalize_lowercase_user_agent_key",
			args: args{
				endpoint: "https://google.com",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("testing").Bytes(),
				headers: map[string][]string{
					"user-agent": {"PartnerBot/1"},
				},
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "200",
				StatusCode: http.StatusOK,
				Method:     http.MethodPost,
				URL:        nil,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{"PartnerBot/1"},
					config.DefaultSignatureHeader.String(): []string{"12345"},
				},
				ResponseHeader: nil,
				Body:           successBody,
				IP:             "",
				Error:          "",
			},
			nFn: func() func() {
				httpmock.Activate()

				httpmock.RegisterResponder(http.MethodPost, "https://google.com",
					httpmock.NewStringResponder(http.StatusOK, string(successBody)))

				return func() {
					httpmock.DeactivateAndReset()
				}
			},
			wantErr: false,
		},
		{
			name: "should_use_default_user_agent_when_custom_is_empty",
			args: args{
				endpoint: "https://google.com",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("testing").Bytes(),
				headers: map[string][]string{
					"User-Agent": {"  "},
				},
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "200",
				StatusCode: http.StatusOK,
				Method:     http.MethodPost,
				URL:        nil,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{defaultUserAgent()},
					config.DefaultSignatureHeader.String(): []string{"12345"},
				},
				ResponseHeader: nil,
				Body:           successBody,
				IP:             "",
				Error:          "",
			},
			nFn: func() func() {
				httpmock.Activate()

				httpmock.RegisterResponder(http.MethodPost, "https://google.com",
					httpmock.NewStringResponder(http.StatusOK, string(successBody)))

				return func() {
					httpmock.DeactivateAndReset()
				}
			},
			wantErr: false,
		},
		{
			name: "should_cut_down_oversized_response_body",
			args: args{
				endpoint: "https://google.com",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("testing").Bytes(),
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "200",
				StatusCode: http.StatusOK,
				Method:     http.MethodPost,
				URL:        nil,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{defaultUserAgent()},
					config.DefaultSignatureHeader.String(): []string{"12345"}, // should equal hmac field above
				},
				ResponseHeader: nil,
				Body:           buf[:config.MaxResponseSize],
				IP:             "",
				Error:          "",
			},
			nFn: func() func() {
				httpmock.Activate()

				httpmock.RegisterResponder(http.MethodPost, "https://google.com",
					httpmock.NewBytesResponder(http.StatusOK, buf))

				return func() {
					httpmock.DeactivateAndReset()
				}
			},
			wantErr: false,
		},
		{
			name: "should_refuse_connection",
			args: args{
				endpoint: "http://localhost:3234",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("bossman").Bytes(),
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "12345",
			},
			want: &Response{
				Status:     "",
				StatusCode: 0,
				Method:     http.MethodPost,
				RequestHeader: http.Header{
					"Accept-Encoding":                      []string{"gzip"},
					"Content-Type":                         []string{constants.ContentTypeJSON},
					"User-Agent":                           []string{defaultUserAgent()},
					config.DefaultSignatureHeader.String(): []string{"12345"}, // should equal hmac field above
				},
				ResponseHeader: nil,
				Body:           nil,
				IP:             "",
				Error:          "connect: connection refused",
			},
			wantErr: true,
		},
		{
			name: "should_error_for_empty_signature_hmac",
			args: args{
				endpoint: "http://localhost:3234",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("bossman").Bytes(),
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: configSignature,
						},
						ReplayAttacks: false,
					},
				},
				hmac: "",
			},
			want: &Response{
				Status:         "",
				StatusCode:     0,
				Method:         "",
				RequestHeader:  nil,
				ResponseHeader: nil,
				Body:           nil,
				IP:             "",
				Error:          "signature header and hmac are required",
			},
			wantErr: true,
		},
		{
			name: "should_error_for_empty_signature_header",
			args: args{
				endpoint: "http://localhost:3234",
				method:   http.MethodPost,
				jsonData: bytes.NewBufferString("bossman").Bytes(),
				project: &datastore.Project{
					UID: "12345",
					Config: &datastore.ProjectConfig{
						Signature: &datastore.SignatureConfiguration{
							Header: config.SignatureHeaderProvider(""),
						},
						ReplayAttacks: false,
					},
				},
				hmac: "css",
			},
			want: &Response{
				Status:         "",
				StatusCode:     0,
				Method:         "",
				RequestHeader:  nil,
				ResponseHeader: nil,
				Body:           nil,
				IP:             "",
				Error:          "signature header and hmac are required",
			},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Dispatcher{client: client, logger: log.New("convoy", log.LevelInfo), ff: fflag.NewFFlag([]string{})}

			if tt.nFn != nil {
				deferFn := tt.nFn()
				defer deferFn()
			}

			got, err := d.SendWebhook(context.Background(), tt.args.endpoint, tt.args.jsonData, tt.args.project.Config.Signature.Header.String(), tt.args.hmac, config.MaxResponseSize, tt.args.headers, config.DefaultRequestIDHeader.String(), "", time.Minute, constants.ContentTypeJSON)
			if tt.wantErr {
				require.NotNil(t, err)
				require.Contains(t, err.Error(), tt.want.Error)
				require.Contains(t, got.Error, tt.want.Error)
			}

			require.Contains(t, got.Status, tt.want.Status)
			require.Equal(t, tt.want.StatusCode, got.StatusCode)
			require.Equal(t, tt.want.Method, got.Method)
			require.Equal(t, tt.want.IP, got.IP)
			require.Equal(t, tt.want.Body, got.Body)
			require.Equal(t, tt.want.RequestHeader, got.RequestHeader)
		})
	}
}

func TestDispatcher_SendFormDataWithSignature(t *testing.T) {
	// Create a test server that expects form data
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "POST", r.Method)
		require.Equal(t, constants.ContentTypeFormURLEncoded, r.Header.Get("Content-Type"))
		require.Equal(t, "test-hmac", r.Header.Get("X-Signature"))

		// Verify the body is form-encoded
		err := r.ParseForm()
		require.NoError(t, err)
		require.Equal(t, "test", r.Form.Get("name"))
		require.Equal(t, "123", r.Form.Get("value"))

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("OK"))
	}))
	defer server.Close()

	d := &Dispatcher{client: http.DefaultClient, logger: log.New("convoy", log.LevelInfo), ff: fflag.NewFFlag([]string{})}

	jsonData := json.RawMessage(`{"name":"test","value":"123"}`)
	project := &datastore.Project{
		Config: &datastore.ProjectConfig{
			Signature: &datastore.SignatureConfiguration{
				Header: config.SignatureHeaderProvider("X-Signature"),
			},
			ReplayAttacks: false,
		},
	}

	got, err := d.SendWebhook(
		context.Background(),
		server.URL,
		jsonData,
		project.Config.Signature.Header.String(),
		"test-hmac",
		config.MaxResponseSize,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		time.Minute,
		constants.ContentTypeFormURLEncoded,
	)

	require.NoError(t, err)
	require.Equal(t, "200 OK", got.Status)
	require.Equal(t, 200, got.StatusCode)
	require.Equal(t, constants.ContentTypeFormURLEncoded, got.RequestHeader.Get("Content-Type"))
	require.Equal(t, "test-hmac", got.RequestHeader.Get("X-Signature"))
}

func TestNewDispatcher(t *testing.T) {
	type args struct {
		httpProxy     string
		enforceSecure bool
	}
	tests := []struct {
		name       string
		args       args
		mockFn     func(license.Licenser)
		wantProxy  bool
		wantErr    bool
		wantErrMsg string
	}{
		{
			name: "should_set_proxy",
			args: args{
				httpProxy:     "https://21.3.32.33:443",
				enforceSecure: false,
			},
			mockFn: func(licenser license.Licenser) {
				l := licenser.(*mocks.MockLicenser)
				l.EXPECT().UseForwardProxy().Return(true)
				l.EXPECT().IpRules().Return(true)
				l.EXPECT().CustomCertificateAuthority().Return(false)
			},
			wantProxy:  true,
			wantErr:    false,
			wantErrMsg: "",
		},
		{
			name: "should_not_set_proxy",
			args: args{
				httpProxy:     "https://21.3.32.33:443",
				enforceSecure: false,
			},
			mockFn: func(licenser license.Licenser) {
				l := licenser.(*mocks.MockLicenser)
				l.EXPECT().UseForwardProxy().Return(false)
				l.EXPECT().IpRules().Return(true)
				l.EXPECT().CustomCertificateAuthority().Return(false)
			},
			wantProxy:  false,
			wantErr:    false,
			wantErrMsg: "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			licenser := mocks.NewMockLicenser(ctrl)
			if tt.mockFn != nil {
				tt.mockFn(licenser)
			}

			d, err := NewDispatcher(
				licenser,
				fflag.NewFFlag([]string{string(fflag.IpRules)}),
				LoggerOption(log.New("convoy", log.LevelInfo)),
				TLSConfigOption(tt.args.enforceSecure, licenser, nil),
				ProxyOption(tt.args.httpProxy),
			)
			if tt.wantErr {
				require.Error(t, err)
				require.Equal(t, tt.wantErrMsg, err.Error())
				return
			}

			require.NoError(t, err)

			// Access the custom transport
			customTransport, ok := d.client.Transport.(*CustomTransport)
			require.True(t, ok, "Transport should be of type *CustomTransport")

			// Access the netjail.Transport
			netJailTransport := customTransport.netJailTransport
			require.NotNil(t, netJailTransport, "Underlying transport should be of type *netjail.Transport")

			if tt.wantProxy {
				require.NotNil(t, netJailTransport.New().Proxy)
			}
		})
	}
}

// TestDispatcherSendRequest tests the basic functionality of SendWebhook
func TestDispatcherSendRequest(t *testing.T) {
	// Start a test server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "POST", r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.Equal(t, "test-hmac", r.Header.Get("X-Signature"))
		require.Equal(t, "test-key", r.Header.Get(config.DefaultRequestIDHeader.String()))

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "success"}`))
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	// Create a new dispatcher
	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"10.0.0.0/8"}),
	)
	require.NoError(t, err)

	// Prepare request data
	jsonData := json.RawMessage(`{"key": "value"}`)
	headers := httpheader.HTTPHeader{
		"X-Custom-Header": []string{"custom-value"},
	}

	// Send request
	resp, err := dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		jsonData,
		"X-Signature",
		"test-hmac",
		1024,
		headers,
		config.DefaultRequestIDHeader.String(),
		"test-key",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	// Assert response
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, `{"status": "success"}`, string(resp.Body))
	require.Equal(t, "custom-value", resp.RequestHeader.Get("X-Custom-Header"))
}

func TestDispatcherCustomRequestIDHeader(t *testing.T) {
	const customHeader = "Split-Request-ID"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "stable-request-id", requestHeaderValue(r.Header, customHeader))
		require.Empty(t, requestHeaderValue(r.Header, config.DefaultRequestIDHeader.String()))

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "success"}`))
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"10.0.0.0/8"}),
	)
	require.NoError(t, err)

	resp, err := dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		json.RawMessage(`{"key": "value"}`),
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		customHeader,
		"stable-request-id",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "stable-request-id", requestHeaderValue(resp.RequestHeader, customHeader))
	require.Contains(t, resp.RequestHeader, customHeader)
	require.Empty(t, requestHeaderValue(resp.RequestHeader, config.DefaultRequestIDHeader.String()))
}

func TestDispatcherRequiresIdempotencyKeyForCustomRequestIDHeader(t *testing.T) {
	const customHeader = "Split-Request-ID"

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"10.0.0.0/8"}),
	)
	require.NoError(t, err)

	_, err = dispatcher.SendWebhook(
		context.Background(),
		"http://127.0.0.1:1",
		json.RawMessage(`{"key": "value"}`),
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		customHeader,
		"",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	require.ErrorIs(t, err, ErrMissingIdempotencyKeyForCustomRequestIDHeader)
}

func requestHeaderValue(header http.Header, key string) string {
	for k, values := range header {
		if strings.EqualFold(k, key) && len(values) > 0 {
			return values[0]
		}
	}
	return ""
}

func TestDispatcherIdempotencyKeyHeaderOverridesCustomHeaders(t *testing.T) {
	const customHeader = "Split-Request-ID"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "event-idempotency-key", requestHeaderValue(r.Header, customHeader))

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "success"}`))
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"10.0.0.0/8"}),
	)
	require.NoError(t, err)

	headers := httpheader.HTTPHeader{
		customHeader: []string{"customer-idempotency-key"},
	}

	resp, err := dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		json.RawMessage(`{"key": "value"}`),
		"X-Signature",
		"test-hmac",
		1024,
		headers,
		customHeader,
		"event-idempotency-key",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "event-idempotency-key", requestHeaderValue(resp.RequestHeader, customHeader))
}

func TestDispatcherDoesNotSetIdempotencyKeyHeaderWhenEmpty(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.Header.Get("X-Convoy-Idempotency-Key"))

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "success"}`))
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"10.0.0.0/8"}),
	)
	require.NoError(t, err)

	resp, err := dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		json.RawMessage(`{"key": "value"}`),
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Empty(t, resp.RequestHeader.Get(config.DefaultRequestIDHeader.String()))
}

// TestDispatcherWithTimeout tests the timeout functionality
func TestDispatcherWithTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"10.0.0.0/8"}),
	)
	require.NoError(t, err)

	// Send request with a short timeout
	_, err = dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		nil,
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		1*time.Second,
		constants.ContentTypeJSON,
	)

	// Assert that we got a timeout error
	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Contains(t, err.Error(), "context deadline exceeded")
}

// TestDispatcherWithBlockedIP tests the IP blocking functionality
func TestDispatcherWithBlockedIP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Times(1).Return(true)
	licenser.EXPECT().IpRules().Times(4).Return(true)

	// Create a dispatcher with a blocklist that includes the test server's IP
	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"127.0.0.0/8"}),
	)
	require.NoError(t, err)

	// Attempt to send a request
	_, err = dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		nil,
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	// Assert that the request was blocked
	require.Error(t, err)
	require.ErrorIs(t, err, netjail.ErrDenied)
	require.Contains(t, err.Error(), "127.0.0.1: address not allowed")
}

// TestDispatcherPopulatesRemoteIP verifies the dispatcher records the resolved
// remote address of the endpoint connection into Response.IP when no proxy applies.
func TestDispatcherPopulatesRemoteIP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "success"}`))
	}))
	defer server.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
	)
	require.NoError(t, err)

	resp, err := dispatcher.SendWebhook(
		context.Background(),
		server.URL,
		json.RawMessage(`{"key": "value"}`),
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.NotEmpty(t, resp.IP, "expected remote IP to be populated")
	parsed := net.ParseIP(resp.IP)
	require.NotNil(t, parsed, "expected resp.IP to be a valid IP, got %q", resp.IP)
	require.True(t, parsed.IsLoopback(), "expected loopback IP from httptest server, got %q", resp.IP)
}

// TestDispatcherSkipsRemoteIPWhenProxyApplies verifies that when a forward proxy
// applies to the request, Response.IP is left empty rather than recording the
// proxy's address (which is not the endpoint).
func TestDispatcherSkipsRemoteIPWhenProxyApplies(t *testing.T) {
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status": "via-proxy"}`))
	}))
	defer proxy.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption(proxy.URL),
	)
	require.NoError(t, err)

	// http target so the configured HTTP proxy applies and the request is routed
	// through the proxy server above instead of dialing the endpoint directly.
	resp, err := dispatcher.SendWebhook(
		context.Background(),
		"http://example.com/webhook",
		json.RawMessage(`{"key": "value"}`),
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		5*time.Second,
		constants.ContentTypeJSON,
	)

	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Empty(t, resp.IP, "expected IP to be empty when a forward proxy applies")
}

// TestDispatcherWithMTLSRespectsIPRules ensures that when an mTLS certificate is provided,
// the dispatcher still enforces IP rules (via netjail) and blocks connections accordingly.
func TestDispatcherWithMTLSRespectsIPRules(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// Sample client certificate and key (testing only)
	clientCert := `-----BEGIN CERTIFICATE-----
MIIDXjCCAkagAwIBAgIBATANBgkqhkiG9w0BAQsFADBTMQswCQYDVQQGEwJVUzEO
MAwGA1UECAwFU3RhdGUxDTALBgNVBAcMBENpdHkxETAPBgNVBAoMCENsaWVudENB
MRIwEAYDVQQDDAlDbGllbnQtQ0EwHhcNMjUxMDI0MDc1MjM4WhcNMjgwNzIwMDc1
MjM4WjBOMQswCQYDVQQGEwJVUzEOMAwGA1UECAwFU3RhdGUxDTALBgNVBAcMBENp
dHkxDzANBgNVBAoMBkNsaWVudDEPMA0GA1UEAwwGY2xpZW50MIIBIjANBgkqhkiG
9w0BAQEFAAOCAQ8AMIIBCgKCAQEA9Bv0GzAzt8ijkjlVP+E66KaNk0f67T5UFiiT
ij4w9hPOzRPlyXhjsixlqNqkm5ASbycWKhHP67SO7Xn+IeKEXdk/N0BHR0pNlh9k
lXpetKnzvrSwm6ldPD9OrXxjYqouvQpEJ/pkKZsUaH5S5Si6tW+KqczPN9JerjIU
OTAPwDr7KN/MwF+Q2de+7UaZ7Chja41NB0lCIQAU18jGtqQpMISNtA2O3YcaXY8J
0DNdjh/yczu7ii3VKvzFNHDGUbkC7VXJbLziGxCFjDBev9IhMxzmpfQS8IsMWeic
iOBD/8Be9ENW0I2YEZfvMubH/rvJPgxIMSgq9jIE1LKuPAGRQwIDAQABo0IwQDAd
BgNVHQ4EFgQUZFs54K2y3wBzj8S8g9aN2ERcElAwHwYDVR0jBBgwFoAUBhhmTRZN
fHlRYCwezjxoQMKQxgswDQYJKoZIhvcNAQELBQADggEBAGV4PSkztoi1vd26oruO
4b11Ylrx0qON9nXj0RJpARoGr3NY674jBITe8ZhSQUc178z08BeaBD1s9joXsMx4
pmWCJSPLWL/h7d5VcT3x+HxOFXgek1q/L4CzbkExPkzu2655JzYcsI18KWSziZ5i
gJDE82c2rYBwMzbKW5yZERPib/EDJP5I1FckApNZepHIp0zaxdgbsSj72nq7YWEs
cGNwawU8GNLRl4b7a87FDoJj5UG9Yh3CRQejz7CVNsmney0bhmNmoB7T4W5NzUsP
S8+eiZZouOkyMjDYK+piAfzKSttLOW2jbFDASqp4EGXzKqG4tM8oVXYsIWfIReRu
ldg=
-----END CERTIFICATE-----`

	clientKey := `-----BEGIN PRIVATE KEY-----
MIIEvgIBADANBgkqhkiG9w0BAQEFAASCBKgwggSkAgEAAoIBAQD0G/QbMDO3yKOS
OVU/4Tropo2TR/rtPlQWKJOKPjD2E87NE+XJeGOyLGWo2qSbkBJvJxYqEc/rtI7t
ef4h4oRd2T83QEdHSk2WH2SVel60qfO+tLCbqV08P06tfGNiqi69CkQn+mQpmxRo
flLlKLq1b4qpzM830l6uMhQ5MA/AOvso38zAX5DZ177tRpnsKGNrjU0HSUIhABTX
yMa2pCkwhI20DY7dhxpdjwnQM12OH/JzO7uKLdUq/MU0cMZRuQLtVclsvOIbEIWM
MF6/0iEzHOal9BLwiwxZ6JyI4EP/wF70Q1bQjZgRl+8y5sf+u8k+DEgxKCr2MgTU
sq48AZFDAgMBAAECggEAB38vE7SuKe520Fm3Aga424Z3iGnoZwFuhxDijLDU3Rts
bJG4Kv22n7UYWPazoalrjE+/F2l21FTPvOa6hMmwA5fVhqz2ydXNpMojBl1jOJlg
yHiqu3Hlajr0suqqiYNGrmL5BxQVoAEVjKrKGr3E+iewsph9I3twKyZgYGwKJJhu
9nrCccyDZHkOjW0KfaL2ppP6WRSSMl4LotBJnc8C//dDxX+zZkYoksII6jRzvPM2
CeVxXILa43AP5rifguG+/wTyjP4PG2c42Ra+Ac4DzHkMwQrwa0gIHQYswN5CRU3G
6Aha8KFt1jjwdEm4muV8Db8ZyeWneUz1mWZdRw/emQKBgQD+2U2zRpb1WNOE9j4w
a9/TgHih1+OYUdFkV9u/4Zc1oCEhjBTUzpnxGlhAlco6Cjw0RjGmrYQ9gCscPdh/
Oz8dPfZZcxSCuw4PFYjGu8OOoYNNeLfj6V8aqAFhROxICkL5EkRv5mZ8YWaPOqIn
MbEBcSaezdk7cVPBbLFUH/2DaQKBgQD1NjssV/fzE+EUeIp6E75LA06nAX2xX1L2
2uDMt/IGEscZLjUhcYS+M+LkuNtW2Yjgy/fzAlw1bMFjHIH9TYsLqAc7u3WcNAXW
7L3DksBPhvknjoZ+i8nkaLFeUG3XnLQaI3drk/vhL5q+dR+KK9PALXeixjHmvFum
Ry57kgTVywKBgQD9u5ky3xs5l4CxJwHv79dfms+AQ5QkeYGC6D6wIokMKSwTXIb5
AeIfPN2VIA3CD6K1YRXaH3RETzGc4q6ErpY+JQz7LirDpj1vIz+Urikb/w7duU1N
K3M29QK6t4aQizb3CQr+ZmSvfcJA5F3BrCXRi7ip78VS+5gqQm+jlF4x0QKBgGMN
AgAalLzq9cuYGY/Qc9jHQDkz3/sLH2854P6w+yG66hPg13Nn8JAIU4nCpk9B1gnA
Oqs989Nc2A1aEaQpc5ZEzI8zXQG4/fbgcJMUr3wwcGqrJubtPqN2KteHM6eZ1CKO
2wlooKFI4oA2vYPJymJhu2bUGooy4e6b6EngJPXbAoGBAJG3A9IYS01CIEe3Aqch
JvevQh041JhSVv78fVtY0YJNE3WZQ5M1GM0PLHIKRJ54DqFq979XVhzSw/t4TeNk
POZjvwZTtrr1jOLClXXnNaM9y/Fo+fVcdEU1M2yEITJOxPfEmejB/4Qeji2ARKtm
C6azzwqUOSsfDcuAS5sfJp/6
-----END PRIVATE KEY-----`

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().UseForwardProxy().Return(true)
	licenser.EXPECT().IpRules().AnyTimes().Return(true)

	dispatcher, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{string(fflag.IpRules)}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
		ProxyOption("nil"),
		AllowListOption([]string{"0.0.0.0/0"}),
		BlockListOption([]string{"127.0.0.0/8"}),
	)
	require.NoError(t, err)

	// Build a tls.Certificate from PEMs
	cert, err := config.LoadClientCertificate(clientCert, clientKey)
	require.NoError(t, err)

	// Attempt to send a request with mTLS enabled
	_, err = dispatcher.SendWebhookWithMTLS(
		context.Background(),
		server.URL,
		nil,
		"X-Signature",
		"test-hmac",
		1024,
		nil,
		config.DefaultRequestIDHeader.String(),
		"",
		5*time.Second,
		"application/json",
		cert,
	)

	// Should be blocked by netjail due to blocklist
	require.Error(t, err)
	require.ErrorIs(t, err, netjail.ErrDenied)
}

func TestDispatcherProxyWithNoProxy(t *testing.T) {
	proxyHit := false
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"proxied": true}`))
	}))
	defer proxyServer.Close()

	directServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"direct": true}`))
	}))
	defer directServer.Close()

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	t.Run("should_bypass_proxy_for_no_proxy_host", func(t *testing.T) {
		proxyHit = false
		t.Setenv("NO_PROXY", "127.0.0.1,localhost")

		licenser := mocks.NewMockLicenser(ctrl)
		licenser.EXPECT().UseForwardProxy().Return(true)
		licenser.EXPECT().IpRules().AnyTimes().Return(false)
		licenser.EXPECT().CustomCertificateAuthority().Return(false)

		dispatcher, err := NewDispatcher(
			licenser,
			fflag.NewFFlag(nil),
			LoggerOption(log.New("convoy", log.LevelInfo)),
			ProxyOption(proxyServer.URL),
			TLSConfigOption(false, licenser, nil),
		)
		require.NoError(t, err)

		resp, err := dispatcher.SendWebhook(
			context.Background(),
			directServer.URL,
			json.RawMessage(`{"test": true}`),
			"X-Signature",
			"test-hmac",
			1024,
			nil,
			config.DefaultRequestIDHeader.String(),
			"",
			5*time.Second,
			constants.ContentTypeJSON,
		)

		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, `{"direct": true}`, string(resp.Body))
		require.False(t, proxyHit, "proxy should not have been hit for NO_PROXY host")
	})
}

func TestDispatcherDefaultProxyFromEnvironment(t *testing.T) {
	directServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"direct": true}`))
	}))
	defer directServer.Close()

	t.Run("should_respect_env_proxy_when_no_config_proxy", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		t.Setenv("NO_PROXY", "127.0.0.1,localhost")

		licenser := mocks.NewMockLicenser(ctrl)
		licenser.EXPECT().IpRules().AnyTimes().Return(false)
		licenser.EXPECT().CustomCertificateAuthority().Return(false)

		dispatcher, err := NewDispatcher(
			licenser,
			fflag.NewFFlag(nil),
			LoggerOption(log.New("convoy", log.LevelInfo)),
			ProxyOption(""),
			TLSConfigOption(false, licenser, nil),
		)
		require.NoError(t, err)

		resp, err := dispatcher.SendWebhook(
			context.Background(),
			directServer.URL,
			json.RawMessage(`{"test": true}`),
			"X-Signature",
			"test-hmac",
			1024,
			nil,
			config.DefaultRequestIDHeader.String(),
			"",
			5*time.Second,
			constants.ContentTypeJSON,
		)

		require.NoError(t, err)
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, `{"direct": true}`, string(resp.Body))
	})
}

func TestNewDispatcherWithNoProxy(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	t.Run("should_set_proxy_with_no_proxy_config", func(t *testing.T) {
		licenser := mocks.NewMockLicenser(ctrl)
		licenser.EXPECT().UseForwardProxy().Return(true)
		licenser.EXPECT().IpRules().Return(true)
		licenser.EXPECT().CustomCertificateAuthority().Return(false)

		d, err := NewDispatcher(
			licenser,
			fflag.NewFFlag([]string{string(fflag.IpRules)}),
			LoggerOption(log.New("convoy", log.LevelInfo)),
			TLSConfigOption(false, licenser, nil),
			ProxyOption("https://proxy.example.com:3128", ".azurewebsites.net,10.0.0.0/8"),
		)
		require.NoError(t, err)

		customTransport, ok := d.client.Transport.(*CustomTransport)
		require.True(t, ok)

		netJailTransport := customTransport.netJailTransport
		require.NotNil(t, netJailTransport)
		require.NotNil(t, netJailTransport.New().Proxy)
	})
}

func TestBlockPrivateNetworks(t *testing.T) {
	tests := []struct {
		name    string
		address string
		blocked bool
	}{
		{name: "public ipv4", address: "1.1.1.1:443", blocked: false},
		{name: "public ipv6", address: "[2606:4700:4700::1111]:443", blocked: false},
		{name: "loopback", address: "127.0.0.1:80", blocked: true},
		{name: "loopback ipv6", address: "[::1]:80", blocked: true},
		{name: "private 10/8", address: "10.0.0.5:80", blocked: true},
		{name: "private 192.168", address: "192.168.1.10:8080", blocked: true},
		{name: "private 172.16", address: "172.16.0.1:80", blocked: true},
		{name: "link-local", address: "169.254.169.254:80", blocked: true},
		{name: "unspecified", address: "0.0.0.0:80", blocked: true},
		{name: "ipv6 ula", address: "[fd00::1]:80", blocked: true},
		{name: "ipv4-mapped loopback", address: "[::ffff:127.0.0.1]:80", blocked: true},
		{name: "nat64-wrapped loopback", address: "[64:ff9b::7f00:1]:80", blocked: true},
		{name: "nat64-wrapped private", address: "[64:ff9b::a00:1]:80", blocked: true},
		{name: "6to4-wrapped loopback", address: "[2002:7f00:1::1]:80", blocked: true},
		{name: "6to4-wrapped private", address: "[2002:a00:1::1]:80", blocked: true},
		{name: "nat64-wrapped public", address: "[64:ff9b::808:808]:80", blocked: false},
		{name: "zoned nat64-wrapped loopback", address: "[64:ff9b::7f00:1%eth0]:80", blocked: true},
		{name: "zoned nat64-wrapped private", address: "[64:ff9b::a00:1%eth0]:80", blocked: true},
		{name: "zoned nat64-wrapped public", address: "[64:ff9b::808:808%eth0]:80", blocked: false},
		{name: "unparseable", address: "not-an-ip:80", blocked: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := blockPrivateNetworks("tcp", tc.address, nil)
			if tc.blocked {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestBlockMetadataEndpoints(t *testing.T) {
	tests := []struct {
		name    string
		address string
		blocked bool
	}{
		// Metadata / link-local targets: blocked regardless of encoding.
		{name: "aws/gcp metadata v4", address: "169.254.169.254:80", blocked: true},
		{name: "link-local v4", address: "169.254.0.1:80", blocked: true},
		{name: "link-local v6", address: "[fe80::1]:80", blocked: true},
		{name: "link-local multicast v6", address: "[ff02::1]:80", blocked: true},
		{name: "aws imds v6", address: "[fd00:ec2::254]:80", blocked: true},
		{name: "ipv4-mapped metadata", address: "[::ffff:169.254.169.254]:80", blocked: true},
		{name: "nat64-wrapped metadata", address: "[64:ff9b::a9fe:a9fe]:80", blocked: true},
		{name: "zoned nat64-wrapped metadata", address: "[64:ff9b::a9fe:a9fe%eth0]:80", blocked: true},
		{name: "6to4-wrapped metadata", address: "[2002:a9fe:a9fe::1]:80", blocked: true},
		{name: "unparseable", address: "not-an-ip:80", blocked: true},

		// General private + public targets: allowed (delivery must keep working).
		{name: "private 10/8", address: "10.0.0.5:80", blocked: false},
		{name: "private 192.168", address: "192.168.1.10:8080", blocked: false},
		{name: "private 172.16", address: "172.16.0.1:80", blocked: false},
		{name: "ipv6 ula non-metadata", address: "[fd12:3456::1]:80", blocked: false},
		{name: "public ipv4", address: "1.1.1.1:443", blocked: false},
		{name: "public ipv6", address: "[2606:4700:4700::1111]:443", blocked: false},
		{name: "nat64-wrapped public", address: "[64:ff9b::808:808]:80", blocked: false},
		{name: "6to4-wrapped public", address: "[2002:0808:0808::1]:80", blocked: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := blockMetadataEndpoints("tcp", tc.address, nil)
			if tc.blocked {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestDeliveryTransport_BlocksMetadataButAllowsPrivate(t *testing.T) {
	// Unlicensed default delivery client dials the metadata IP: refused.
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	licenser := mocks.NewMockLicenser(ctrl)
	licenser.EXPECT().IpRules().Return(false).AnyTimes()

	d, err := NewDispatcher(
		licenser,
		fflag.NewFFlag([]string{}),
		LoggerOption(log.New("convoy", log.LevelInfo)),
	)
	require.NoError(t, err)

	req, err := http.NewRequest(http.MethodGet, "http://169.254.169.254:80", nil)
	require.NoError(t, err)
	_, err = d.client.Do(req)
	require.Error(t, err)
	require.Contains(t, err.Error(), "ssrf guard")

	// A private RFC1918 target is still allowed to dial (it fails to connect, but
	// not with an ssrf-guard rejection), so self-hosted internal delivery keeps
	// working. Bound the dial with a short context so an unreachable host does
	// not ride the full dialer timeout.
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, "http://10.255.255.1:9", nil)
	require.NoError(t, err)
	_, err = d.client.Do(req)
	if err != nil {
		require.NotContains(t, err.Error(), "ssrf guard")
	}
}

func TestNotificationTransport_SSRFGuardBlocksPrivate(t *testing.T) {
	// No proxy configured, so egress is direct: a user-controlled notification
	// URL resolving to a private/loopback host is refused at dial time.
	client := &http.Client{Transport: newNotificationTransport(&http.Transport{}, false)}

	_, err := client.Get("http://127.0.0.1:9")
	require.Error(t, err)
	require.Contains(t, err.Error(), "ssrf guard")
}

func TestHardenNotificationTLS(t *testing.T) {
	// The webhook insecure_skip_verify flag must not carry into notifications.
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	hardenNotificationTLS(tr)
	require.False(t, tr.TLSClientConfig.InsecureSkipVerify)
	require.Equal(t, uint16(tls.VersionTLS12), tr.TLSClientConfig.MinVersion)

	// A nil base TLS config gets a secure default.
	tr2 := &http.Transport{}
	hardenNotificationTLS(tr2)
	require.NotNil(t, tr2.TLSClientConfig)
	require.False(t, tr2.TLSClientConfig.InsecureSkipVerify)
	require.Equal(t, uint16(tls.VersionTLS12), tr2.TLSClientConfig.MinVersion)
}

type ssrfRoundTripFunc func(*http.Request) (*http.Response, error)

func (f ssrfRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNotificationRoundTripper_BypassesGuardForProxyHopOnly(t *testing.T) {
	var bypass bool
	inner := ssrfRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		bypass, _ = req.Context().Value(ssrfBypassKey{}).(bool)
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})

	proxyURL, _ := url.Parse("http://proxy.internal:3128")

	// Proxied request: the dial hits the trusted proxy, so the guard is bypassed.
	proxied := &notificationRoundTripper{base: inner, proxy: func(*http.Request) (*url.URL, error) { return proxyURL, nil }}
	req, _ := http.NewRequest(http.MethodGet, "http://hooks.slack.com", nil)
	_, err := proxied.RoundTrip(req)
	require.NoError(t, err)
	require.True(t, bypass)

	// Direct request (proxy returns nil, e.g. NO_PROXY): the guard stays active.
	bypass = false
	direct := &notificationRoundTripper{base: inner, proxy: func(*http.Request) (*url.URL, error) { return nil, nil }}
	req2, _ := http.NewRequest(http.MethodGet, "http://internal.host", nil)
	_, err = direct.RoundTrip(req2)
	require.NoError(t, err)
	require.False(t, bypass)
}

func TestDispatcherDoLimitsDecodedResponseBody(t *testing.T) {
	const limit int64 = 50 * 1024
	for _, encoding := range []string{"identity", "gzip"} {
		for _, size := range []int{128, 1024 * 1024} {
			t.Run(fmt.Sprintf("%s/%d", encoding, size), func(t *testing.T) {
				payload := bytes.Repeat([]byte("a"), size)
				body := payload
				if encoding == "gzip" {
					var compressed bytes.Buffer
					writer := gzip.NewWriter(&compressed)
					_, err := writer.Write(payload)
					require.NoError(t, err)
					require.NoError(t, writer.Close())
					body = compressed.Bytes()
					require.Less(t, len(body), int(limit))
				}
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Encoding", encoding)
					// The dispatcher stops reading at the limit and closes the body,
					// so writing an oversized response may fail with a reset.
					_, _ = w.Write(body)
				}))
				defer server.Close()
				req, err := http.NewRequest(http.MethodPost, server.URL, nil)
				require.NoError(t, err)
				// Keep gzip decoding in the dispatcher rather than the HTTP transport.
				req.Header.Set("Accept-Encoding", "gzip")
				dispatcher := &Dispatcher{logger: log.New("convoy", log.LevelInfo)}
				response := &Response{}
				require.NoError(t, dispatcher.do(req, response, limit, server.Client()))
				expected := payload
				if int64(len(expected)) > limit {
					expected = expected[:limit]
				}
				require.Len(t, response.Body, len(expected))
				require.Equal(t, expected, response.Body)
			})
		}
	}
}

func TestDispatcherDoPreservesHeadersOnInvalidGzip(t *testing.T) {
	var compressed bytes.Buffer
	writer := gzip.NewWriter(&compressed)
	_, err := writer.Write([]byte("accepted"))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	for _, tt := range []struct {
		name  string
		body  []byte
		limit int64
	}{
		{name: "truncated header", body: compressed.Bytes(), limit: 1},
		{name: "invalid header", body: []byte("not a gzip response"), limit: 1024},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", "gzip")
				w.Header().Set("X-Delivery-Result", "accepted")
				w.WriteHeader(http.StatusOK)
				_, writeErr := w.Write(tt.body)
				require.NoError(t, writeErr)
			}))
			defer server.Close()
			req, requestErr := http.NewRequest(http.MethodPost, server.URL, nil)
			require.NoError(t, requestErr)
			// Explicit encoding keeps the transport from decompressing the response.
			req.Header.Set("Accept-Encoding", "gzip")
			dispatcher := &Dispatcher{logger: log.New("convoy", log.LevelInfo)}
			response := &Response{}
			require.Error(t, dispatcher.do(req, response, tt.limit, server.Client()))
			require.Equal(t, http.StatusOK, response.StatusCode)
			require.Equal(t, "200 OK", response.Status)
			require.Equal(t, "accepted", response.ResponseHeader.Get("X-Delivery-Result"))
			require.Equal(t, "gzip", response.ResponseHeader.Get("Content-Encoding"))
		})
	}
}
