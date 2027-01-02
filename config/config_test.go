package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/kelseyhightower/envconfig"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"

	"github.com/frain-dev/convoy"
)

func Test_EnvironmentTakesPrecedence(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		testType  string
		envConfig string
	}{
		{
			name:      "Port (number)",
			key:       "PORT",
			testType:  "number",
			envConfig: "8080",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup.
			os.Setenv(tc.key, tc.envConfig)
			defer os.Unsetenv(tc.key)

			configFile := "./testdata/Test_ConfigurationFromEnvironment/convoy.json"
			err := LoadConfig(configFile)
			require.NoError(t, err)

			cfg, _ := Get()

			// Assert.
			switch tc.testType {
			case "number":
				port, e := strconv.ParseInt(tc.envConfig, 10, 64)
				require.NoError(t, e)
				require.Equal(t, port, int64(cfg.Server.HTTP.Port))
			}
		})
	}
}

func Test_NilEnvironmentVariablesDontOverride(t *testing.T) {
	tests := []struct {
		name      string
		key       string
		testType  string
		envConfig string
		expected  string
	}{
		{
			name:      "Port (number)",
			key:       "PORT",
			testType:  "number",
			envConfig: "0",
			expected:  "8080",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Setup.
			configFile := "./testdata/Test_ConfigurationFromEnvironment/convoy.json"
			err := LoadConfig(configFile)

			require.NoError(t, err)

			cfg, _ := Get()

			// Assert.
			switch tc.testType {
			case "number":
				port, e := strconv.ParseInt(tc.expected, 10, 64)
				require.NoError(t, e)
				require.Equal(t, port, int64(cfg.Server.HTTP.Port))
			}
		})
	}
}

func TestServerReadTimeoutFromEnv(t *testing.T) {
	t.Setenv("CONVOY_SERVER_READ_TIMEOUT", "60")

	c := DefaultConfiguration
	require.NoError(t, envconfig.Process("convoy", &c))
	require.Equal(t, uint64(60), c.Server.HTTP.ReadTimeout)
}

func TestEnsureJwtConfigRequiresSecrets(t *testing.T) {
	t.Setenv("CONVOY_JWT_SECRET", "")
	t.Setenv("CONVOY_JWT_REFRESH_SECRET", "")

	err := ensureJwtConfig(&JwtRealmOptions{Enabled: true})
	require.EqualError(t, err, "jwt secret is required when jwt realm is enabled")

	err = ensureJwtConfig(&JwtRealmOptions{Enabled: true, Secret: "access"})
	require.EqualError(t, err, "jwt refresh secret is required when jwt realm is enabled")

	err = ensureJwtConfig(&JwtRealmOptions{Enabled: true, Secret: "access", RefreshSecret: "refresh"})
	require.NoError(t, err)
}

func TestLoadConfig(t *testing.T) {
	type args struct {
		path string
	}
	tests := []struct {
		name       string
		args       args
		wantCfg    Configuration
		wantErr    bool
		wantErrMsg string
	}{
		{
			name: "should_load_config_successfully",
			args: args{
				path: "./testdata/Config/valid-convoy.json",
			},
			wantCfg: Configuration{
				APIVersion:       DefaultAPIVersion,
				Host:             "localhost:5005",
				ConsumerPoolSize: 100,
				QueueProvider:    RedisQueueProvider,
				Database: DatabaseConfiguration{
					Type:               PostgresDatabaseProvider,
					Scheme:             "postgres",
					Host:               "inside-config-file",
					Username:           "postgres",
					Password:           "postgres",
					Database:           "convoy",
					Options:            "sslmode=disable&connect_timeout=30",
					Port:               5432,
					SetConnMaxLifetime: 3600,
				},
				Redis: RedisConfiguration{
					Scheme: "redis",
					Host:   "localhost",
					Port:   8379,
				},
				Retention: RetentionConfiguration{
					Enabled: true,
					Period:  "720h",
				},
				WebhookArchiving: WebhookArchivingConfiguration{
					Enabled:  true,
					Interval: "1h",
				},
				CircuitBreaker: CircuitBreakerConfiguration{
					SampleRate:                  30,
					ErrorTimeout:                30,
					FailureThreshold:            70,
					SuccessThreshold:            5,
					ObservabilityWindow:         5,
					MinimumRequestCount:         10,
					ConsecutiveFailureThreshold: 10,
				},
				Server: ServerConfiguration{
					HTTP: HTTPServerConfiguration{
						Port:        80,
						IngestPort:  5009,
						AgentPort:   5008,
						WorkerPort:  5006,
						ReadTimeout: 30,
					},
				},
				Logger: LoggerConfiguration{
					Level: "error",
				},
				MaxResponseSize: 40 * 1024,
				Environment:     OSSEnvironment,
				Auth: AuthConfiguration{
					Native: NativeRealmOptions{
						Enabled: true,
					},
					Jwt: JwtRealmOptions{
						Enabled:       true,
						Secret:        "test-access-secret",
						RefreshSecret: "test-refresh-secret",
					},
					Portal: PortalRealmOptions{
						Enabled: true,
					},
					IsSignupEnabled: true,
				},
				Billing: BillingConfiguration{
					UsageSource: BillingUsageSourcePostgres,
				},
				StoragePolicy: StoragePolicyConfiguration{
					Type: "on-prem",
					OnPrem: OnPremStorage{
						Path: convoy.DefaultOnPremDir,
					},
				},
				Tracer: TracerConfiguration{
					OTel: OTelConfiguration{
						SampleRate:         1.0,
						InsecureSkipVerify: true,
					},
				},
				Metrics: MetricsConfiguration{
					IsEnabled: false,
					Backend:   "prometheus",
					Prometheus: PrometheusMetricsConfiguration{
						SampleTime:                      5,
						QueryTimeout:                    30,
						MaterializedViewRefreshInterval: 2,
					},
				},
				Dispatcher: DispatcherConfiguration{
					InsecureSkipVerify: false,
					AllowList:          []string{"0.0.0.0/0", "::/0"},
					BlockList:          []string{"127.0.0.0/8", "::1/128"},
					PingMethods:        []string{"HEAD", "GET", "POST"},
					SkipPingValidation: false,
				},
				WorkerExecutionMode:        DefaultExecutionMode,
				InstanceIngestRate:         1000,
				ApiRateLimit:               1000,
				VerifyDynamicEventsTimeout: 30,
				SSOService:                 DefaultConfiguration.SSOService,
				Queue:                      DefaultConfiguration.Queue,
				Cache:                      DefaultConfiguration.Cache,
			},
			wantErr:    false,
			wantErrMsg: "",
		},
		{
			name: "should_load_config_successfully - redis cluster",
			args: args{
				path: "./testdata/Config/valid-convoy-redis-cluster.json",
			},
			wantCfg: Configuration{
				APIVersion:       DefaultAPIVersion,
				Host:             "localhost:5005",
				ConsumerPoolSize: 100,
				QueueProvider:    RedisQueueProvider,
				Retention:        DefaultConfiguration.Retention,
				WebhookArchiving: DefaultConfiguration.WebhookArchiving,
				Database: DatabaseConfiguration{
					Type:               PostgresDatabaseProvider,
					Scheme:             "postgres",
					Host:               "inside-config-file",
					Username:           "postgres",
					Password:           "postgres",
					Database:           "convoy",
					Options:            "sslmode=disable&connect_timeout=30",
					Port:               5432,
					SetConnMaxLifetime: 3600,
				},
				CircuitBreaker: CircuitBreakerConfiguration{
					SampleRate:                  30,
					ErrorTimeout:                30,
					FailureThreshold:            70,
					SuccessThreshold:            5,
					ObservabilityWindow:         5,
					MinimumRequestCount:         10,
					ConsecutiveFailureThreshold: 10,
				},
				Redis: RedisConfiguration{
					Scheme:    "redis",
					Host:      "localhost",
					Port:      6379,
					Addresses: "localhost:7001,localhost:7002,localhost:7003,localhost:7004,localhost:7005,localhost:7006",
				},
				Server: ServerConfiguration{
					HTTP: HTTPServerConfiguration{
						Port:        80,
						AgentPort:   5008,
						IngestPort:  5009,
						WorkerPort:  5006,
						ReadTimeout: 30,
					},
				},
				Logger: LoggerConfiguration{
					Level: "error",
				},
				MaxResponseSize: 40 * 1024,
				Environment:     OSSEnvironment,
				Auth: AuthConfiguration{
					Native: NativeRealmOptions{
						Enabled: true,
					},
					Jwt: JwtRealmOptions{
						Enabled:       true,
						Secret:        "test-access-secret",
						RefreshSecret: "test-refresh-secret",
					},
					Portal: PortalRealmOptions{
						Enabled: true,
					},
					IsSignupEnabled: true,
				},
				Billing: BillingConfiguration{
					UsageSource: BillingUsageSourcePostgres,
				},
				StoragePolicy: StoragePolicyConfiguration{
					Type: "on-prem",
					OnPrem: OnPremStorage{
						Path: convoy.DefaultOnPremDir,
					},
				},
				Tracer: TracerConfiguration{
					OTel: OTelConfiguration{
						SampleRate:         1.0,
						InsecureSkipVerify: true,
					},
				},
				Metrics: MetricsConfiguration{
					IsEnabled: false,
					Backend:   "prometheus",
					Prometheus: PrometheusMetricsConfiguration{
						SampleTime:                      5,
						QueryTimeout:                    30,
						MaterializedViewRefreshInterval: 2,
					},
				},
				Dispatcher: DispatcherConfiguration{
					InsecureSkipVerify: false,
					AllowList:          []string{"0.0.0.0/0", "::/0"},
					BlockList:          []string{"127.0.0.0/8", "::1/128"},
					PingMethods:        []string{"HEAD", "GET", "POST"},
					SkipPingValidation: false,
				},
				InstanceIngestRate:         1000,
				ApiRateLimit:               1000,
				VerifyDynamicEventsTimeout: 30,
				WorkerExecutionMode:        DefaultExecutionMode,
				SSOService:                 DefaultConfiguration.SSOService,
				Queue:                      DefaultConfiguration.Queue,
				Cache:                      DefaultConfiguration.Cache,
			},
			wantErr:    false,
			wantErrMsg: "",
		},
		{
			name: "should_switch_to_default_MaxResponseSize_for_zero_config",
			args: args{
				path: "./testdata/Config/zero-max-response-size-convoy.json",
			},
			wantCfg: Configuration{
				APIVersion:       DefaultAPIVersion,
				Host:             "localhost:5005",
				Retention:        DefaultConfiguration.Retention,
				WebhookArchiving: DefaultConfiguration.WebhookArchiving,
				ConsumerPoolSize: 100,
				QueueProvider:    RedisQueueProvider,
				CircuitBreaker: CircuitBreakerConfiguration{
					SampleRate:                  30,
					ErrorTimeout:                30,
					FailureThreshold:            70,
					SuccessThreshold:            5,
					ObservabilityWindow:         5,
					MinimumRequestCount:         10,
					ConsecutiveFailureThreshold: 10,
				},
				Database: DatabaseConfiguration{
					Type:               PostgresDatabaseProvider,
					Scheme:             "postgres",
					Host:               "inside-config-file",
					Username:           "postgres",
					Password:           "postgres",
					Database:           "convoy",
					Options:            "sslmode=disable&connect_timeout=30",
					Port:               5432,
					SetConnMaxLifetime: 3600,
				},
				Redis: RedisConfiguration{
					Scheme: "redis",
					Host:   "localhost",
					Port:   8379,
				},
				Server: ServerConfiguration{
					HTTP: HTTPServerConfiguration{
						Port:        80,
						AgentPort:   5008,
						IngestPort:  5009,
						WorkerPort:  5006,
						ReadTimeout: 30,
					},
				},
				Logger: LoggerConfiguration{
					Level: "error",
				},
				MaxResponseSize: MaxResponseSize,
				Environment:     OSSEnvironment,
				Auth: AuthConfiguration{
					Native: NativeRealmOptions{
						Enabled: true,
					},
					Jwt: JwtRealmOptions{
						Enabled:       true,
						Secret:        "test-access-secret",
						RefreshSecret: "test-refresh-secret",
					},
					Portal: PortalRealmOptions{
						Enabled: true,
					},
					IsSignupEnabled: true,
				},
				Billing: BillingConfiguration{
					UsageSource: BillingUsageSourcePostgres,
				},
				StoragePolicy: StoragePolicyConfiguration{
					Type: "on-prem",
					OnPrem: OnPremStorage{
						Path: convoy.DefaultOnPremDir,
					},
				},
				Tracer: TracerConfiguration{
					OTel: OTelConfiguration{
						SampleRate:         1.0,
						InsecureSkipVerify: true,
					},
				},
				Metrics: MetricsConfiguration{
					IsEnabled: false,
					Backend:   "prometheus",
					Prometheus: PrometheusMetricsConfiguration{
						SampleTime:                      5,
						QueryTimeout:                    30,
						MaterializedViewRefreshInterval: 2,
					},
				},
				Dispatcher: DispatcherConfiguration{
					InsecureSkipVerify: false,
					AllowList:          []string{"0.0.0.0/0", "::/0"},
					BlockList:          []string{"127.0.0.0/8", "::1/128"},
					PingMethods:        []string{"HEAD", "GET", "POST"},
					SkipPingValidation: false,
				},
				InstanceIngestRate:         1000,
				ApiRateLimit:               1000,
				VerifyDynamicEventsTimeout: 30,
				WorkerExecutionMode:        DefaultExecutionMode,
				SSOService:                 DefaultConfiguration.SSOService,
				Queue:                      DefaultConfiguration.Queue,
				Cache:                      DefaultConfiguration.Cache,
			},
			wantErr:    false,
			wantErrMsg: "",
		},
		{
			name: "should_error_for_empty_ssl_key_file",
			args: args{
				path: "./testdata/Config/empty-ssl-key-file.json",
			},
			wantCfg:    Configuration{},
			wantErr:    true,
			wantErrMsg: "both cert_file and key_file are required for ssl",
		},
		{
			name: "should_error_for_empty_ssl_cert_file",
			args: args{
				path: "./testdata/Config/empty-ssl-cert-file.json",
			},
			wantCfg:    Configuration{},
			wantErr:    true,
			wantErrMsg: "both cert_file and key_file are required for ssl",
		},
		{
			name: "should_error_for_empty_redis_dsn",
			args: args{
				path: "./testdata/Config/empty-redis-dsn.json",
			},
			wantErr:    true,
			wantErrMsg: "redis queue dsn is empty",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := LoadConfig(tt.args.path)

			if tt.wantErr {
				require.NotNil(t, err)
				require.Equal(t, tt.wantErrMsg, err.Error())
				return
			}

			require.NoError(t, err)

			cfg, err := Get()
			require.NoError(t, err)

			require.Equal(t, tt.wantCfg, cfg)
		})
	}
}

func TestConfigDefaults(t *testing.T) {
	err := LoadConfig("./testdata/Config/empty-config", func(c *Configuration) error {
		c.Auth.Jwt.Secret = "test-access-secret"
		c.Auth.Jwt.RefreshSecret = "test-refresh-secret"
		return nil
	})
	require.NoError(t, err)

	cfg, err := Get()
	require.NoError(t, err)

	expectedCFG := DefaultConfiguration
	expectedCFG.MaxResponseSize = MaxResponseSize
	expectedCFG.Auth.Jwt.Secret = "test-access-secret"
	expectedCFG.Auth.Jwt.RefreshSecret = "test-refresh-secret"
	require.Equal(t, expectedCFG, cfg)
}

func TestOverride(t *testing.T) {
	type args struct {
		path string
	}

	tests := []struct {
		name           string
		args           args
		config         *Configuration
		expectedConfig *Configuration
		configType     string
	}{
		{
			name: "should_override_database_configuration",
			args: args{
				path: "./testdata/Config/valid-convoy.json",
			},
			config: &Configuration{
				Database: DatabaseConfiguration{
					Type:                  PostgresDatabaseProvider,
					SetMaxOpenConnections: 10,
					SetMaxIdleConnections: 10,
					SetConnMaxLifetime:    3600,
				},
			},
			expectedConfig: &Configuration{
				Database: DatabaseConfiguration{
					Type:                  PostgresDatabaseProvider,
					Scheme:                "postgres",
					Host:                  "inside-config-file",
					Username:              "postgres",
					Password:              "postgres",
					Database:              "convoy",
					Options:               "sslmode=disable&connect_timeout=30",
					Port:                  5432,
					SetMaxOpenConnections: 10,
					SetMaxIdleConnections: 10,
					SetConnMaxLifetime:    3600,
				},
			},
			configType: "database",
		},
		{
			name: "should_override_queue_configuration",
			args: args{
				path: "./testdata/Config/valid-convoy.json",
			},
			config: &Configuration{
				Database: DatabaseConfiguration{
					Type:                  PostgresDatabaseProvider,
					SetMaxOpenConnections: 10,
					SetMaxIdleConnections: 10,
					SetConnMaxLifetime:    3600,
					Host:                  "localhost",
				},
				Redis: RedisConfiguration{
					Host: "localhost",
					Port: 6379,
				},
			},
			expectedConfig: &Configuration{
				Redis: RedisConfiguration{
					Scheme: "redis",
					Host:   "localhost",
					Port:   6379,
				},
			},
			configType: "queue",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange.
			// Setup Global Config.
			err := LoadConfig(tc.args.path)
			require.NoError(t, err)

			// Act.
			err = Override(tc.config)
			require.NoError(t, err)

			// Assert.
			c, err := Get()
			require.Nil(t, err)

			switch tc.configType {
			case "database":
				require.Equal(t, tc.expectedConfig.Database, c.Database)
			case "queue":
				require.Equal(t, tc.expectedConfig.Redis, c.Redis)
			default:
			}
		})
	}
}

func Test_DatabaseConfigurationBuildDsn(t *testing.T) {
	tests := []struct {
		name        string
		dbConfig    DatabaseConfiguration
		expectedDsn string
	}{
		{
			name: "handles happy path Postgres config",
			dbConfig: DatabaseConfiguration{
				Type:               PostgresDatabaseProvider,
				Scheme:             "postgres",
				Host:               "localhost",
				Username:           "postgres",
				Password:           "postgres",
				Database:           "convoy",
				Options:            "sslmode=disable&connect_timeout=30",
				Port:               5432,
				SetConnMaxLifetime: 3600,
			},
			expectedDsn: "postgres://postgres:postgres@localhost:5432/convoy?sslmode=disable&connect_timeout=30",
		},
		{
			name: "escapes special characters in the password",
			dbConfig: DatabaseConfiguration{
				Type:               PostgresDatabaseProvider,
				Scheme:             "postgres",
				Host:               "localhost",
				Username:           "asdf12345",
				Password:           "Password1234@#%^/?:",
				Database:           "convoy",
				Options:            "sslmode=disable&connect_timeout=30",
				Port:               5432,
				SetConnMaxLifetime: 3600,
			},
			expectedDsn: "postgres://asdf12345:Password1234%40%23%25%5E%2F%3F%3A@localhost:5432/convoy?sslmode=disable&connect_timeout=30",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actualDsn := tc.dbConfig.BuildDsn()
			require.Equal(t, tc.expectedDsn, actualDsn)

			u, err := url.Parse(actualDsn)
			require.NoError(t, err)

			require.Equal(t, tc.dbConfig.Scheme, u.Scheme)
			require.Equal(t, tc.dbConfig.Host, u.Hostname())
			require.Equal(t, tc.dbConfig.Username, u.User.Username())
			actualPassword, passwordSet := u.User.Password()
			require.True(t, passwordSet)
			require.Equal(t, tc.dbConfig.Password, actualPassword)
			expectedPath := fmt.Sprintf("/%s", tc.dbConfig.Database)
			require.Equal(t, expectedPath, u.Path)

			parsedPort, e := strconv.ParseInt(u.Port(), 10, 64)
			require.NoError(t, e)
			require.Equal(t, int64(tc.dbConfig.Port), parsedPort)
		})
	}
}

func TestResolveEffectiveLicense(t *testing.T) {
	tests := []struct {
		name           string
		envKey         string
		checkoutKey    string
		expectedKey    string
		expectedSource string
	}{
		{
			name:           "env wins over checkout",
			envKey:         "  env-license  ",
			checkoutKey:    "checkout-license",
			expectedKey:    "env-license",
			expectedSource: LicenseSourceEnv,
		},
		{
			name:           "checkout used when env empty",
			envKey:         "   ",
			checkoutKey:    "checkout-license",
			expectedKey:    "checkout-license",
			expectedSource: LicenseSourceGuestCheckout,
		},
		{
			name:           "unset when both empty",
			envKey:         "",
			checkoutKey:    "  ",
			expectedKey:    "",
			expectedSource: "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			key, source := ResolveEffectiveLicense(tc.envKey, tc.checkoutKey)
			require.Equal(t, tc.expectedKey, key)
			require.Equal(t, tc.expectedSource, source)
		})
	}
}

func TestResolveCheckoutLicenseKey(t *testing.T) {
	tests := []struct {
		name        string
		checkoutKey string
		licenseKey  string
		source      string
		expected    string
	}{
		{
			name:        "checkout key wins",
			checkoutKey: "  checkout-key  ",
			licenseKey:  "license-key",
			source:      LicenseSourceEnv,
			expected:    "checkout-key",
		},
		{
			name:        "legacy guest row falls back to license key",
			checkoutKey: "  ",
			licenseKey:  "  legacy-guest-key  ",
			source:      LicenseSourceGuestCheckout,
			expected:    "legacy-guest-key",
		},
		{
			name:        "env override is not a resubscribe",
			checkoutKey: "",
			licenseKey:  "env-key",
			source:      LicenseSourceEnv,
			expected:    "",
		},
		{
			name:        "unknown source is treated as first purchase",
			checkoutKey: "",
			licenseKey:  "some-key",
			source:      "",
			expected:    "",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, ResolveCheckoutLicenseKey(tc.checkoutKey, tc.licenseKey, tc.source))
		})
	}
}

func TestResolveBillingLicenseKey(t *testing.T) {
	tests := []struct {
		name         string
		effectiveKey string
		checkoutKey  string
		source       string
		expected     string
	}{
		{
			name:         "env override addresses overwatch with the effective key",
			effectiveKey: "  env-key  ",
			checkoutKey:  "checkout-key",
			source:       LicenseSourceEnv,
			expected:     "env-key",
		},
		{
			name:         "guest checkout uses the purchased checkout key",
			effectiveKey: "checkout-key",
			checkoutKey:  "  checkout-key  ",
			source:       LicenseSourceGuestCheckout,
			expected:     "checkout-key",
		},
		{
			name:         "legacy guest row without checkout column falls back to effective key",
			effectiveKey: "  legacy-guest-key  ",
			checkoutKey:  "",
			source:       LicenseSourceGuestCheckout,
			expected:     "legacy-guest-key",
		},
		{
			name:         "env source with blank effective key falls back to checkout key",
			effectiveKey: "  ",
			checkoutKey:  "checkout-key",
			source:       LicenseSourceEnv,
			expected:     "checkout-key",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.expected, ResolveBillingLicenseKey(tc.effectiveKey, tc.checkoutKey, tc.source))
		})
	}
}

func TestBillingServiceURL(t *testing.T) {
	// OSS (no API key, no URL): default to prod Overwatch so catalog/checkout
	// reach the billing service without operator config. Mode stays OSS.
	ossCfg := DefaultConfiguration
	require.Equal(t, DefaultOverwatchHost, ossCfg.BillingServiceURL())
	require.Equal(t, BillingModeOSS, ossCfg.BillingMode(""))
	require.False(t, ossCfg.UsesOrgBilling())

	// Licensed self-hosted (no API key): same prod default; mode is licensed.
	require.Equal(t, DefaultOverwatchHost, ossCfg.BillingServiceURL())
	require.Equal(t, BillingModeLicensedSelfHosted, ossCfg.BillingMode("license-key"))

	// Self-hosted with an explicit URL override is honoured verbatim.
	shOverride := DefaultConfiguration
	shOverride.Billing.URL = "https://billing.internal.example"
	require.Equal(t, "https://billing.internal.example", shOverride.BillingServiceURL())

	// Cloud (API key + explicit URL): the configured URL is used, mode is cloud.
	cloudCfg := DefaultConfiguration
	cloudCfg.Billing.APIKey = "ovw_test_key"
	cloudCfg.Billing.URL = "https://overwatch.example.cloud"
	require.Equal(t, "https://overwatch.example.cloud", cloudCfg.BillingServiceURL())
	require.Equal(t, BillingModeCloud, cloudCfg.BillingMode(""))
	require.True(t, cloudCfg.UsesOrgBilling())

	// Cloud misconfig (API key, no URL): never invent a host. The empty result
	// keeps the client unbuilt, and Billing.Validate fails closed at load.
	cloudNoURL := DefaultConfiguration
	cloudNoURL.Billing.APIKey = "ovw_test_key"
	require.Equal(t, "", cloudNoURL.BillingServiceURL())
	require.Error(t, cloudNoURL.Billing.Validate())
}

func TestBillingUsageSource(t *testing.T) {
	// Cloud usage defaults to local Postgres byte columns.
	require.Equal(t, BillingUsageSourcePostgres, DefaultConfiguration.Billing.UsageSource)

	valid := []string{"", BillingUsageSourcePostgres, BillingUsageSourceBillingService}
	for _, src := range valid {
		cfg := DefaultConfiguration
		cfg.Billing.UsageSource = src
		require.NoError(t, cfg.Billing.Validate(), "usage source %q should be valid", src)
	}

	// Whitespace is trimmed in place so a padded config value still selects the
	// intended source via the handler's exact-match check.
	padded := DefaultConfiguration
	padded.Billing.UsageSource = "  billing_service  "
	require.NoError(t, padded.Billing.Validate())
	require.Equal(t, BillingUsageSourceBillingService, padded.Billing.UsageSource)

	invalid := DefaultConfiguration
	invalid.Billing.UsageSource = "clickhouse"
	require.Error(t, invalid.Billing.Validate())
}

func Test_PostgresQueueProviderSkipsRedisDSN(t *testing.T) {
	c := DefaultConfiguration
	c.QueueProvider = PostgresQueueProvider
	c.Redis = RedisConfiguration{}
	c.Auth.Jwt.Secret = "test-access-secret"
	c.Auth.Jwt.RefreshSecret = "test-refresh-secret"
	require.NoError(t, validate(&c))
}

func Test_RedisQueueProviderRequiresDSN(t *testing.T) {
	c := DefaultConfiguration
	c.QueueProvider = RedisQueueProvider
	c.Redis = RedisConfiguration{}
	require.EqualError(t, validate(&c), "redis queue dsn is empty")
}

// postgresQueueBaseConfig is DefaultConfiguration with the unrelated required
// fields satisfied, so these tests fail only on queue validation.
func postgresQueueBaseConfig() Configuration {
	c := DefaultConfiguration
	c.Auth.Jwt.Secret = "test-secret"
	c.Auth.Jwt.RefreshSecret = "test-refresh-secret"
	return c
}

func Test_PostgresQueueDefaults(t *testing.T) {
	c := postgresQueueBaseConfig()
	c.QueueProvider = PostgresQueueProvider

	require.NoError(t, validate(&c))

	q := c.Queue.Postgres
	require.Equal(t, DefaultPostgresQueueBatchSize, q.BatchSize)
	require.Equal(t, DefaultPostgresQueueBatchWaitMs, q.BatchWaitMs)
	require.Equal(t, DefaultPostgresQueueWriteConcurrency, q.WriteConcurrency)
	require.Equal(t, DefaultPostgresQueueLeaseTimeoutSecs, q.LeaseTimeoutSeconds)
	require.Equal(t, DefaultPostgresQueueClaimBatchSize, q.ClaimBatchSize)
	require.Equal(t, DefaultPostgresQueuePollIdleMs, q.PollIdleMs)
	require.Equal(t, 2*time.Millisecond, q.BatchWait())
	require.Equal(t, 90*time.Second, q.LeaseTimeout())
	require.Equal(t, 5*time.Millisecond, q.PollIdle())
}

func Test_PostgresQueueValidation(t *testing.T) {
	tests := []struct {
		name    string
		queue   PostgresQueueConfiguration
		pool    int
		wantErr string
	}{
		{
			name:  "explicit values are kept",
			queue: PostgresQueueConfiguration{BatchSize: 128, BatchWaitMs: 5, WriteConcurrency: 4, LeaseTimeoutSeconds: 120},
			pool:  50,
		},
		{
			name:    "batch size below one",
			queue:   PostgresQueueConfiguration{BatchSize: -1},
			wantErr: "queue.postgres.batch_size must be between 1 and 10000, got -1",
		},
		{
			name:    "batch size above the statement bound",
			queue:   PostgresQueueConfiguration{BatchSize: 10001},
			wantErr: "queue.postgres.batch_size must be between 1 and 10000, got 10001",
		},
		{
			name:    "negative batch wait",
			queue:   PostgresQueueConfiguration{BatchWaitMs: -1},
			wantErr: "queue.postgres.batch_wait_ms must be at least 1, got -1",
		},
		{
			name:    "write concurrency below one",
			queue:   PostgresQueueConfiguration{WriteConcurrency: -2},
			wantErr: "queue.postgres.write_concurrency must be at least 1, got -2",
		},
		{
			name:    "lease below the floor",
			queue:   PostgresQueueConfiguration{LeaseTimeoutSeconds: 5},
			wantErr: "queue.postgres.lease_timeout_seconds must be at least 30, got 5",
		},
		{
			// Flushers hold a pool connection each, so this is the setting that
			// silently starves reads if it is allowed through.
			name:    "write concurrency at the pool size",
			queue:   PostgresQueueConfiguration{WriteConcurrency: 10},
			pool:    10,
			wantErr: "queue.postgres.write_concurrency (10) must be below database.max_open_conn (10) so queue writes cannot starve reads on the same pool",
		},
		{
			name:    "write concurrency above the pool size",
			queue:   PostgresQueueConfiguration{WriteConcurrency: 64},
			pool:    50,
			wantErr: "queue.postgres.write_concurrency (64) must be below database.max_open_conn (50) so queue writes cannot starve reads on the same pool",
		},
		{
			// An unset pool is bounded at DefaultMaxOpenConnections, so the
			// starvation check still applies and is measured against it.
			name:    "unset pool is measured against the default",
			queue:   PostgresQueueConfiguration{WriteConcurrency: DefaultMaxOpenConnections},
			pool:    0,
			wantErr: fmt.Sprintf("queue.postgres.write_concurrency (%d) must be below database.max_open_conn (%d) so queue writes cannot starve reads on the same pool", DefaultMaxOpenConnections, DefaultMaxOpenConnections),
		},
		{
			name:  "unset pool admits concurrency below the default",
			queue: PostgresQueueConfiguration{WriteConcurrency: 64},
			pool:  0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := postgresQueueBaseConfig()
			c.QueueProvider = PostgresQueueProvider
			c.Queue.Postgres = tc.queue
			c.Database.SetMaxOpenConnections = tc.pool

			err := validate(&c)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func Test_WorkerPoolUndersized(t *testing.T) {
	tests := []struct {
		name     string
		provider QueueProvider
		pool     int
		workers  int
		want     bool
	}{
		{
			name:     "fewer connections than consumers",
			provider: PostgresQueueProvider,
			pool:     50,
			workers:  100,
			want:     true,
		},
		{
			name:     "one connection per consumer",
			provider: PostgresQueueProvider,
			pool:     100,
			workers:  100,
		},
		{
			name:     "more connections than consumers",
			provider: PostgresQueueProvider,
			pool:     200,
			workers:  100,
		},
		{
			// An unset pool is not unlimited: the pool builder substitutes
			// DefaultMaxOpenConnections, so the shortfall is real and the
			// operator never named the number it is measured against.
			name:     "unset pool below consumers",
			provider: PostgresQueueProvider,
			pool:     0,
			workers:  DefaultMaxOpenConnections + 1,
			want:     true,
		},
		{
			name:     "unset pool above consumers",
			provider: PostgresQueueProvider,
			pool:     0,
			workers:  DefaultMaxOpenConnections - 1,
		},
		{
			// Redis mode draws no queue traffic from this pool, so the ratio
			// carries no meaning there.
			name:     "redis ignores the ratio",
			provider: RedisQueueProvider,
			pool:     50,
			workers:  100,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := postgresQueueBaseConfig()
			c.QueueProvider = tc.provider
			c.Database.SetMaxOpenConnections = tc.pool
			c.ConsumerPoolSize = tc.workers

			require.Equal(t, tc.want, c.WorkerPoolUndersized())
		})
	}
}

// Redis deployments must not be held to the postgres queue's validation, since
// none of those settings apply to them.
func Test_PostgresQueueValidationSkippedForRedis(t *testing.T) {
	c := postgresQueueBaseConfig()
	c.QueueProvider = RedisQueueProvider
	c.Queue.Postgres = PostgresQueueConfiguration{WriteConcurrency: 9999, LeaseTimeoutSeconds: 1}

	require.NoError(t, validate(&c))
}

func Test_PostgresCacheDefaults(t *testing.T) {
	c := postgresQueueBaseConfig()
	c.QueueProvider = PostgresQueueProvider

	require.NoError(t, validate(&c))

	pc := c.Cache.Postgres
	require.Equal(t, DefaultPostgresCacheLocalReadTTLMs, pc.LocalReadTTLMs)
	require.Equal(t, DefaultPostgresCacheLocalReadSize, pc.LocalReadSize)
	require.Equal(t, time.Second, pc.LocalReadTTL())
}

func Test_PostgresCacheLocalReadsDisabled(t *testing.T) {
	c := postgresQueueBaseConfig()
	c.QueueProvider = PostgresQueueProvider
	c.Cache.Postgres.LocalReadTTLMs = -1

	require.NoError(t, validate(&c))
	require.Zero(t, c.Cache.Postgres.LocalReadTTL(), "a negative ttl must disable local reads, not shorten them")
}

func Test_PostgresCacheValidation(t *testing.T) {
	tests := []struct {
		name    string
		cache   PostgresCacheConfiguration
		wantErr string
	}{
		{
			name:  "ttl at the ceiling is allowed",
			cache: PostgresCacheConfiguration{LocalReadTTLMs: maxPostgresCacheLocalReadTTLMs},
		},
		{
			name:    "ttl above the ceiling is rejected",
			cache:   PostgresCacheConfiguration{LocalReadTTLMs: maxPostgresCacheLocalReadTTLMs + 1},
			wantErr: "cache.postgres.local_read_ttl_ms must be at most",
		},
		{
			name:    "negative size is rejected",
			cache:   PostgresCacheConfiguration{LocalReadSize: -1},
			wantErr: "cache.postgres.local_read_size must be at least 1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := postgresQueueBaseConfig()
			c.QueueProvider = PostgresQueueProvider
			c.Cache.Postgres = tc.cache

			err := validate(&c)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func Test_PostgresCacheValidationSkippedForRedis(t *testing.T) {
	c := postgresQueueBaseConfig()
	c.QueueProvider = RedisQueueProvider
	c.Cache.Postgres.LocalReadTTLMs = maxPostgresCacheLocalReadTTLMs + 1

	require.NoError(t, validate(&c), "postgres cache tuning is irrelevant in redis mode")
}

func Test_RedisConfigurationBuildDsnLiteralCredentials(t *testing.T) {
	tests := []struct {
		name     string
		username string
		password string
	}{
		{name: "plain", username: "user", password: "secret"},
		{name: "password only", password: "secret"},
		{name: "slash", password: "pa/ss"},
		{name: "hash", password: "pa#ss"},
		{name: "question mark", password: "pa?ss"},
		{name: "percent", password: "pa%ss"},
		{name: "percent followed by hex digits", password: "pa%41ss"},
		{name: "space", password: "pa ss"},
		{name: "at and colon", username: "us@er", password: "pa:s@s"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rc := RedisConfiguration{
				Scheme:   "redis",
				Host:     "localhost",
				Port:     6379,
				Username: tc.username,
				Password: tc.password,
				Database: "2",

				CredentialsFormat: RedisCredentialsFormatLiteral,
			}

			dsn := rc.BuildDsn()
			require.Len(t, dsn, 1)

			opts, err := redis.ParseURL(dsn[0])
			require.NoError(t, err)
			require.Equal(t, "localhost:6379", opts.Addr)
			require.Equal(t, tc.username, opts.Username)
			require.Equal(t, tc.password, opts.Password)
			require.Equal(t, 2, opts.DB)
		})
	}
}

func Test_RedisConfigurationBuildDsnLegacyCredentials(t *testing.T) {
	tests := []struct {
		name     string
		format   string
		username string
		password string
		want     string
	}{
		{name: "default unchanged", username: "user", password: "secret", want: "redis://user:secret@localhost:6379/2"},
		{name: "explicit legacy unchanged", format: "legacy", username: "user", password: "secret", want: "redis://user:secret@localhost:6379/2"},
		{name: "password only unchanged", password: "secret", want: "redis://:secret@localhost:6379/2"},
		{name: "pre-encoded password kept as is", password: "demo%40password", want: "redis://:demo%40password@localhost:6379/2"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rc := RedisConfiguration{
				Scheme:            "redis",
				Host:              "localhost",
				Port:              6379,
				Username:          tc.username,
				Password:          tc.password,
				Database:          "2",
				CredentialsFormat: tc.format,
			}

			dsn := rc.BuildDsn()
			require.Equal(t, []string{tc.want}, dsn)

			opts, err := redis.ParseURL(dsn[0])
			require.NoError(t, err)
			require.Equal(t, tc.username, opts.Username)
			// legacy: percent-encoded values are decoded by the URL parser
			require.Equal(t, strings.ReplaceAll(tc.password, "%40", "@"), opts.Password)
		})
	}
}

func Test_RedisConfigurationLiteralPercentPassword(t *testing.T) {
	rc := RedisConfiguration{
		Scheme: "redis", Host: "localhost", Port: 6379,
		Password: "demo%40password", CredentialsFormat: "literal",
	}
	opts, err := redis.ParseURL(rc.BuildDsn()[0])
	require.NoError(t, err)
	require.Equal(t, "demo%40password", opts.Password)
}

func Test_RedisCredentialsFormatEnv(t *testing.T) {
	t.Setenv("CONVOY_REDIS_CREDENTIALS_FORMAT", "literal")
	var rc RedisConfiguration
	require.NoError(t, envconfig.Process("", &rc))
	require.Equal(t, "literal", rc.CredentialsFormat)
}

func Test_RedisCredentialsFormatValidation(t *testing.T) {
	for _, format := range []string{"", "legacy", "literal", "LITERAL"} {
		require.NoError(t, validateRedisCredentialsFormat(RedisConfiguration{CredentialsFormat: format}), format)
	}

	for _, format := range []string{"litteral", "raw", "true"} {
		err := validateRedisCredentialsFormat(RedisConfiguration{CredentialsFormat: format})
		require.Error(t, err, format)
		require.Contains(t, err.Error(), "redis.credentials_format")
	}

	c := &Configuration{Redis: RedisConfiguration{Scheme: "redis", Host: "localhost", Port: 6379, CredentialsFormat: "litteral"}}
	require.Error(t, validate(c))
}

func TestDatabaseConfigurationUnixSocket(t *testing.T) {
	cfg := DatabaseConfiguration{
		Scheme: "postgres", Host: "/run/pg & test", Port: 5433,
		Username: "postgres", Password: "a/b", Database: "convoy",
		Options: "sslmode=disable&application_name=convoy",
	}
	pool, err := pgxpool.ParseConfig(cfg.BuildDsn())
	require.NoError(t, err)
	conn := pool.ConnConfig
	require.Equal(t, cfg.Host, conn.Host)
	require.Equal(t, uint16(5433), conn.Port)
	require.Equal(t, cfg.Database, conn.Database)
	require.Equal(t, cfg.Username, conn.User)
	require.Equal(t, cfg.Password, conn.Password)
	require.Equal(t, "convoy", conn.RuntimeParams["application_name"])

	cfg.DSN = "postgres:///other?host=/tmp"
	require.Equal(t, cfg.DSN, cfg.BuildDsn())
}

func TestRedisConfigurationUnixSocket(t *testing.T) {
	cfg := RedisConfiguration{
		Scheme: "unix", Host: "/run/redis #1.sock", Port: 6379,
		Username: "default", Password: "a/b", CredentialsFormat: RedisCredentialsFormatLiteral,
		Database: "3",
	}
	opts, err := redis.ParseURL(cfg.BuildDsn()[0])
	require.NoError(t, err)
	require.Equal(t, "unix", opts.Network)
	require.Equal(t, cfg.Host, opts.Addr)
	require.Equal(t, 3, opts.DB)
	require.Equal(t, cfg.Username, opts.Username)
	require.Equal(t, cfg.Password, opts.Password)

	cfg = RedisConfiguration{Scheme: "unix", Host: "/tmp/redis.sock"}
	require.Equal(t, []string{"unix:///tmp/redis.sock"}, cfg.BuildDsn())
}
