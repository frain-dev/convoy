package task

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hibiken/asynq"
	"github.com/oklog/ulid/v2"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/internal/pkg/fflag"
	"github.com/frain-dev/convoy/internal/pkg/license"
	log "github.com/frain-dev/convoy/pkg/logger"
	"github.com/frain-dev/convoy/pkg/msgpack"
	endpointurl "github.com/frain-dev/convoy/pkg/url"
	"github.com/frain-dev/convoy/util"
)

type BulkOnboardBatch struct {
	ProjectID string            `json:"project_id"`
	BatchID   string            `json:"batch_id"`
	Items     []BulkOnboardItem `json:"items"`
}

type BulkOnboardItem struct {
	Name         string `json:"name"`
	URL          string `json:"url"`
	EventType    string `json:"event_type"`
	AuthUsername string `json:"auth_username"`
	AuthPassword string `json:"auth_password"`
}

type BulkOnboardDeps struct {
	EndpointRepo               datastore.EndpointRepository
	SubRepo                    datastore.SubscriptionRepository
	ProjectRepo                datastore.ProjectRepository
	Licenser                   license.Licenser
	FeatureFlag                *fflag.FFlag
	FeatureFlagFetcher         fflag.FeatureFlagFetcher
	EarlyAdopterFeatureFetcher fflag.EarlyAdopterFeatureFetcher
	Logger                     log.Logger
}

func ProcessBulkOnboard(deps BulkOnboardDeps) func(context.Context, *asynq.Task) error {
	return func(ctx context.Context, t *asynq.Task) error {
		var batch BulkOnboardBatch

		err := msgpack.DecodeMsgPack(t.Payload(), &batch)
		if err != nil {
			// Fallback to JSON
			err = json.Unmarshal(t.Payload(), &batch)
			if err != nil {
				deps.Logger.ErrorContext(ctx, "failed to decode bulk onboard payload", "error", err)
				return err
			}
		}

		project, err := deps.ProjectRepo.FetchProjectByID(ctx, batch.ProjectID)
		if err != nil {
			deps.Logger.ErrorContext(ctx, fmt.Sprintf("failed to fetch project %s for bulk onboard: %v", batch.ProjectID, err))
			return err
		}

		var successCount, skipCount, failCount int
		for _, item := range batch.Items {
			// Re-validate the URL here: the queue payload is a trust boundary, so
			// the API layer's validation (services.ValidateEndpointURL) must be
			// re-applied before creating anything from it.
			if urlErr := validateOnboardItemURL(item.URL, project); urlErr != nil {
				deps.Logger.ErrorContext(ctx, invalidOnboardURLLogMessage(item.URL, urlErr))
				failCount++
				continue
			}

			// Check for existing endpoint with the same URL
			existingEndpoint, findErr := deps.EndpointRepo.FindEndpointByTargetURL(ctx, project.UID, item.URL)
			var endpointID string
			var endpointCreated bool

			if findErr != nil && !errors.Is(findErr, datastore.ErrEndpointNotFound) {
				deps.Logger.ErrorContext(ctx, fmt.Sprintf("bulk onboard: failed to look up endpoint by URL %q: %v", util.RedactURL(item.URL), findErr))
				failCount++
				continue
			}

			if existingEndpoint != nil {
				deps.Logger.WarnContext(ctx, fmt.Sprintf("bulk onboard: endpoint with URL %q already exists (uid=%s), skipping creation", util.RedactURL(item.URL), existingEndpoint.UID))
				endpointID = existingEndpoint.UID
			} else {
				endpoint, epErr := buildEndpoint(ctx, deps, project, item)
				if epErr != nil {
					deps.Logger.ErrorContext(ctx, fmt.Sprintf("bulk onboard: failed to build endpoint %q: %v", item.Name, epErr))
					failCount++
					continue
				}

				epErr = deps.EndpointRepo.CreateEndpoint(ctx, endpoint, project.UID)
				if epErr != nil {
					deps.Logger.ErrorContext(ctx, fmt.Sprintf("bulk onboard: failed to create endpoint %q: %v", item.Name, epErr))
					failCount++
					continue
				}
				endpointID = endpoint.UID
				endpointCreated = true
			}

			// Enforce MultipleEndpointSubscriptions setting.
			// Note: there is a TOCTOU race between CountEndpointSubscriptions and CreateSubscription,
			// but this is acceptable as MultipleEndpointSubscriptions is a project config preference,
			// not a hard uniqueness constraint.
			if !project.Config.MultipleEndpointSubscriptions {
				count, countErr := deps.SubRepo.CountEndpointSubscriptions(ctx, project.UID, endpointID, "")
				if countErr != nil {
					deps.Logger.ErrorContext(ctx, fmt.Sprintf("bulk onboard: failed to count subscriptions for endpoint %q: %v", item.Name, countErr))
					failCount++
					continue
				}
				if count > 0 {
					deps.Logger.WarnContext(ctx, fmt.Sprintf("bulk onboard: subscription already exists for endpoint %s, skipping (MultipleEndpointSubscriptions disabled)", endpointID))
					skipCount++
					continue
				}
			}

			subscription := buildSubscription(ctx, project.UID, endpointID, item, deps.Licenser, deps.Logger)
			subErr := deps.SubRepo.CreateSubscription(ctx, project.UID, subscription)
			if subErr != nil {
				deps.Logger.ErrorContext(ctx, fmt.Sprintf("bulk onboard: failed to create subscription for endpoint %q: %v", item.Name, subErr))
				// Clean up orphaned endpoint if we just created it
				if endpointCreated {
					if delErr := deps.EndpointRepo.DeleteEndpoint(ctx, &datastore.Endpoint{UID: endpointID}, project.UID); delErr != nil {
						deps.Logger.ErrorContext(ctx, fmt.Sprintf("bulk onboard: failed to clean up orphaned endpoint %s: %v", endpointID, delErr))
					}
				}
				failCount++
				continue
			}
			successCount++
		}

		deps.Logger.InfoContext(ctx, fmt.Sprintf("bulk onboard batch %s: %d succeeded, %d skipped, %d failed", batch.BatchID, successCount, skipCount, failCount))

		if successCount == 0 && skipCount == 0 && failCount > 0 {
			return fmt.Errorf("bulk onboard batch %s: all %d items failed", batch.BatchID, failCount)
		}

		return nil
	}
}

// validateOnboardItemURL mirrors services.ValidateEndpointURL (which worker/task
// cannot import without a cycle): valid endpoint template, http/https only, and
// https enforced when the project requires secure endpoints.
// validateOnboardItemURL re-applies the shared endpoint URL rule
// (pkg/url.ValidateEndpointURL) to a queue payload item. The queue is a trust
// boundary, so the API layer's validation must be re-run here before creating
// anything from the item.
func validateOnboardItemURL(rawURL string, project *datastore.Project) error {
	enforceSecure := project.Config != nil && project.Config.SSL != nil && project.Config.SSL.EnforceSecureEndpoints
	_, err := endpointurl.ValidateEndpointURL(rawURL, enforceSecure)
	return err
}

// invalidOnboardURLLogMessage builds the log line for a rejected queue item.
// Only the redacted URL and a fixed failure reason are logged: raw validation
// errors (e.g. from url.Parse) can echo the full URL, including credentials.
func invalidOnboardURLLogMessage(rawURL string, err error) string {
	return fmt.Sprintf("bulk onboard: invalid endpoint URL %q: %s", util.RedactURL(rawURL), onboardURLFailureReason(err))
}

func onboardURLFailureReason(err error) string {
	for _, known := range []error{
		endpointurl.ErrEndpointURLRequired,
		endpointurl.ErrHTTPSOnly,
		endpointurl.ErrInvalidEndpointScheme,
		endpointurl.ErrURLTemplateNotEnabled,
		endpointurl.ErrURLTemplateInvalidToken,
		endpointurl.ErrURLTemplateUnsupportedPart,
		endpointurl.ErrURLTemplateInvalidURL,
	} {
		if errors.Is(err, known) {
			return known.Error()
		}
	}
	return "malformed endpoint URL"
}

func buildEndpoint(ctx context.Context, deps BulkOnboardDeps, project *datastore.Project, item BulkOnboardItem) (*datastore.Endpoint, error) {
	uid := ulid.Make().String()

	sc, err := util.GenerateSecret()
	if err != nil {
		return nil, err
	}

	endpoint := &datastore.Endpoint{
		UID:                uid,
		ProjectID:          project.UID,
		Name:               item.Name,
		Url:                item.URL,
		AppID:              uid,
		Status:             datastore.ActiveEndpointStatus,
		ContentType:        "application/json",
		AdvancedSignatures: true,
		Secrets: []datastore.Secret{
			{
				UID:       ulid.Make().String(),
				Value:     sc,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	if !deps.Licenser.AdvancedEndpointMgmt() {
		endpoint.HttpTimeout = convoy.HTTP_TIMEOUT
	}

	// Set basic auth if both username and password provided
	if item.AuthUsername != "" && item.AuthPassword != "" {
		if deps.Licenser.BasicAuthEndpointAuth() {
			basicAuthEnabled := deps.FeatureFlag.CanAccessOrgFeature(
				ctx, fflag.BasicAuthEndpoint, deps.FeatureFlagFetcher, deps.EarlyAdopterFeatureFetcher, project.OrganisationID)
			if basicAuthEnabled {
				endpoint.Authentication = &datastore.EndpointAuthentication{
					Type: datastore.BasicAuthentication,
					BasicAuth: &datastore.BasicAuth{
						UserName: item.AuthUsername,
						Password: item.AuthPassword,
					},
				}
			} else {
				deps.Logger.WarnContext(ctx, fmt.Sprintf("bulk onboard: basic auth feature flag not enabled for org %s, skipping auth for endpoint %q",
					project.OrganisationID, item.Name))
			}
		} else {
			deps.Logger.WarnContext(ctx, fmt.Sprintf("bulk onboard: basic auth not licensed, skipping auth for endpoint %q", item.Name))
		}
	}

	return endpoint, nil
}

func buildSubscription(ctx context.Context, projectID, endpointID string, item BulkOnboardItem, licenser license.Licenser, logger log.Logger) *datastore.Subscription {
	eventType := item.EventType
	if eventType == "" {
		eventType = "*"
	}

	if !licenser.AdvancedSubscriptions() && eventType != "*" {
		logger.WarnContext(ctx, fmt.Sprintf("bulk onboard: advanced subscriptions not licensed, ignoring event type filter %q", eventType))
		eventType = "*"
	}

	return &datastore.Subscription{
		UID:          ulid.Make().String(),
		ProjectID:    projectID,
		Name:         fmt.Sprintf("%s-%s-subscription", item.Name, endpointID),
		Type:         datastore.SubscriptionTypeAPI,
		EndpointID:   endpointID,
		DeliveryMode: datastore.AtLeastOnceDeliveryMode,
		FilterConfig: &datastore.FilterConfiguration{
			EventTypes: []string{eventType},
			Filter: datastore.FilterSchema{
				Headers:    datastore.M{},
				Body:       datastore.M{},
				RawHeaders: datastore.M{},
				RawBody:    datastore.M{},
			},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
}
