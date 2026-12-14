package models

import (
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/frain-dev/convoy/datastore"
	"github.com/stretchr/testify/require"
)

func TestEndpointResponseReadOnlyCredentialProjection(t *testing.T) {
	e := &datastore.Endpoint{
		Name:            "Example endpoint",
		SlackWebhookURL: "fixture-notification",
		Authentication: &datastore.EndpointAuthentication{
			ApiKey: &datastore.ApiKey{HeaderName: "X-Example", HeaderValue: "fixture-api-value"},
			OAuth2: &datastore.OAuth2{
				ClientID: "fixture-client", ClientSecret: "fixture-client-secret",
				SigningKey: &datastore.OAuth2SigningKey{D: "fixture-signing-key"},
			},
		},
	}
	viewer, err := json.Marshal(EndpointResponse{Endpoint: e, RedactCredentials: true})
	require.NoError(t, err)
	require.Contains(t, string(viewer), "Example endpoint")
	require.Contains(t, string(viewer), "X-Example")
	require.Contains(t, string(viewer), "fixture-client")
	for _, secret := range []string{"fixture-notification", "fixture-api-value", "fixture-client-secret", "fixture-signing-key"} {
		require.NotContains(t, string(viewer), secret)
		editor, err := json.Marshal(EndpointResponse{Endpoint: e})
		require.NoError(t, err)
		require.Contains(t, string(editor), secret)
	}
}

func TestSourceResponseReadOnlyCredentialProjection(t *testing.T) {
	source := &datastore.Source{
		Name: "Example source",
		Verifier: &datastore.VerifierConfig{
			HMac:      &datastore.HMac{Header: "X-Example", Secret: "fixture-hmac-value"},
			BasicAuth: &datastore.BasicAuth{UserName: "example", Password: "fixture-basic-password"},
			ApiKey:    &datastore.ApiKey{HeaderValue: "fixture-source-key"},
		},
		PubSub: &datastore.PubSubConfig{
			Sqs:    &datastore.SQSPubSubConfig{QueueName: "example-queue", AccessKeyID: "fixture-sqs-id", SecretKey: "fixture-sqs-secret"},
			Google: &datastore.GooglePubSubConfig{ServiceAccount: []byte("fixture-service-account")},
			Kafka:  &datastore.KafkaPubSubConfig{Auth: &datastore.KafkaAuth{Password: "fixture-kafka-password"}},
			Amqp:   &datastore.AmqpPubSubConfig{Auth: &datastore.AmqpCredentials{Password: "fixture-amqp-password"}},
		},
	}
	viewer, err := json.Marshal(SourceResponse{Source: source, RedactCredentials: true})
	require.NoError(t, err)
	editor, err := json.Marshal(SourceResponse{Source: source})
	require.NoError(t, err)
	require.Contains(t, string(viewer), "X-Example")
	require.Contains(t, string(viewer), "example-queue")
	for _, secret := range []string{
		"fixture-hmac-value", "fixture-basic-password", "fixture-source-key", "fixture-sqs-id",
		"fixture-sqs-secret", base64.StdEncoding.EncodeToString([]byte("fixture-service-account")),
		"fixture-kafka-password", "fixture-amqp-password",
	} {
		require.NotContains(t, string(viewer), secret)
		require.Contains(t, string(editor), secret)
	}
}
