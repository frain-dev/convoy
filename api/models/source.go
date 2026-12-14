package models

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/frain-dev/convoy/datastore"
	m "github.com/frain-dev/convoy/internal/pkg/middleware"
	"github.com/frain-dev/convoy/util"
)

type CreateSource struct {
	// Source name.
	Name string `json:"name" valid:"required~please provide a source name"`

	// Source Type.
	Type datastore.SourceType `json:"type" valid:"required~please provide a type,supported_source~unsupported source type"`

	// Use this to specify one of our predefined source types.
	Provider datastore.SourceProvider `json:"provider"`

	// Custom response is used to define a custom response for incoming
	// webhooks project sources only.
	CustomResponse CustomResponse `json:"custom_response"`

	// Verifiers are used to verify webhook events ingested in incoming
	// webhooks projects. If set, type is required and match the verifier
	// type object you choose.
	Verifier VerifierConfig `json:"verifier" validate:"optional"`

	// PubSub are used to specify message broker sources for outgoing
	// webhooks projects.
	PubSub PubSubConfig `json:"pub_sub"`

	// IdempotencyKeys are used to specify parts of a webhook request to uniquely
	// identify the event in an incoming webhooks project.
	IdempotencyKeys []string `json:"idempotency_keys"`

	// EventTypeLocation is used to specify where Convoy should read the event type
	// from an incoming webhook request.
	EventTypeLocation string `json:"event_type_location"`

	// Function is a javascript function used to mutate the payload
	// immediately after ingesting an event
	BodyFunction *string `json:"body_function"`

	// Function is a javascript function used to mutate the headers
	// immediately after ingesting an event
	HeaderFunction *string `json:"header_function"`
}

func (cs *CreateSource) Validate() error {
	if !util.IsStringEmpty(string(cs.Provider)) {
		if !cs.Provider.IsValid() {
			return errors.New("please provide a valid source provider")
		}

		if err := validateSourceForProvider(cs); err != nil {
			return err
		}
	}

	if err := util.Validate(cs); err != nil {
		return err
	}

	if err := validateSourceVerifier(cs.Verifier); err != nil {
		return err
	}

	if err := validateIdempotencyKeyFormat(cs.IdempotencyKeys); err != nil {
		return err
	}

	if err := validateEventTypeLocation(cs.EventTypeLocation); err != nil {
		return err
	}

	if err := validateEventTypeLocationVerifierCompatibility(cs.Provider, cs.Verifier.Type, cs.EventTypeLocation); err != nil {
		return err
	}

	return nil
}

func validateSourceVerifier(cfg VerifierConfig) error {
	if cfg.Type == datastore.HMacVerifier && cfg.HMac == nil {
		return errors.New("invalid verifier config for hmac")
	}

	if cfg.Type == datastore.APIKeyVerifier && cfg.ApiKey == nil {
		return errors.New("invalid verifier config for api key")
	}

	if cfg.Type == datastore.BasicAuthVerifier && cfg.BasicAuth == nil {
		return errors.New("invalid verifier config for basic auth")
	}

	return nil
}

func validateEventTypeLocationVerifierCompatibility(provider datastore.SourceProvider, verifierType datastore.VerifierType, location string) error {
	if !datastore.EventTypeLocationUsesRequestMetadata(location) {
		return nil
	}

	if datastore.SourceProviderUsesPayloadSignature(provider) {
		return errors.New("event type location cannot use request headers or query parameters with payload signature verification")
	}

	return validateEventTypeLocationVerifierTypeCompatibility(verifierType, location)
}

func validateEventTypeLocationVerifierTypeCompatibility(verifierType datastore.VerifierType, location string) error {
	if datastore.EventTypeLocationUsesRequestMetadata(location) && datastore.VerifierTypeUsesPayloadSignature(verifierType) {
		return errors.New("event type location cannot use request headers or query parameters with payload signature verification")
	}

	return nil
}

func validateIdempotencyKeyFormat(input []string) error {
	for _, s := range input {
		parts := strings.Split(s, ".")
		if len(parts) < 3 {
			return fmt.Errorf("not enough parts set for idempotency key location with value: %s", s)
		}

		switch parts[0] {
		case "request", "req":
			switch parts[1] {
			case "Header", "header", "Body", "body", "QueryParam", "query":
				continue
			default:
				return fmt.Errorf("unsupported input format for idempotency key location with value: %s", s)
			}
		default:
			return fmt.Errorf("unsupported input format for idempotency key location with value: %s", s)
		}
	}

	return nil
}

func validateEventTypeLocation(input string) error {
	if input == "" {
		return nil
	}

	parts := strings.SplitN(input, ".", 3)
	if len(parts) != 3 {
		return fmt.Errorf("not enough parts set for event type location with value: %s", input)
	}

	for _, part := range parts {
		if part != strings.TrimSpace(part) {
			return fmt.Errorf("unsupported input format for event type location with value: %s", input)
		}
	}

	if parts[0] != "request" && parts[0] != "req" {
		return fmt.Errorf("unsupported input format for event type location with value: %s", input)
	}

	if parts[2] == "" {
		return fmt.Errorf("empty selector set for event type location with value: %s", input)
	}

	switch strings.ToLower(parts[1]) {
	case "body":
		return nil
	case "header", "query", "queryparam":
		if strings.Contains(parts[2], ".") {
			return fmt.Errorf("nested selector unsupported for event type location with value: %s", input)
		}
		return nil
	default:
		return fmt.Errorf("unsupported input format for event type location with value: %s", input)
	}
}

func validateSourceForProvider(newSource *CreateSource) error {
	if util.IsStringEmpty(newSource.Name) {
		return errors.New("please provide a source name")
	}

	if !newSource.Type.IsValid() {
		return errors.New("please provide a valid source type")
	}

	if !newSource.Provider.IsValid() {
		return errors.New("please provide a valid source provider")
	}

	switch newSource.Provider {
	case datastore.GithubSourceProvider,
		datastore.ShopifySourceProvider,
		datastore.TwitterSourceProvider:
		verifierConfig := newSource.Verifier
		if verifierConfig.Type != datastore.HMacVerifier {
			return fmt.Errorf("hmac verifier is required for %s source", newSource.Provider)
		}
		if verifierConfig.HMac == nil || verifierConfig.HMac.Secret == "" {
			return fmt.Errorf("hmac secret is required for %s source", newSource.Provider)
		}
	}

	return nil
}

type UpdateSource struct {
	// Source name.
	Name *string `json:"name" valid:"required~please provide a source name"`

	// Source Type.
	Type datastore.SourceType `json:"type" valid:"required~please provide a type,supported_source~unsupported source type"`

	// Use this to specify one of our predefined source types.
	Provider datastore.SourceProvider `json:"provider"`

	// This is used to manually enable/disable the source.
	IsDisabled *bool `json:"is_disabled"`

	// Soecfy header you want convoy to save from the ingest request and forward to your endpoints when the event is dispatched.
	ForwardHeaders []string `json:"forward_headers"`

	// Custom response is used to define a custom response for incoming
	// webhooks project sources only.
	CustomResponse UpdateCustomResponse `json:"custom_response"`

	// Verifiers are used to verify webhook events ingested in incoming
	// webhooks projects.  If set, type is required and match the verifier
	// type object you choose.
	Verifier VerifierConfig `json:"verifier" validate:"optional"`

	// PubSub are used to specify message broker sources for outgoing
	// webhooks projects, you only need to specify this when the source type is `pub_sub`.
	PubSub *PubSubConfig `json:"pub_sub"`

	// IdempotencyKeys are used to specify parts of a webhook request to uniquely
	// identify the event in an incoming webhooks project.
	IdempotencyKeys []string `json:"idempotency_keys"`

	// EventTypeLocation is used to specify where Convoy should read the event type
	// from an incoming webhook request.
	EventTypeLocation *string `json:"event_type_location"`

	// Function is a javascript function used to mutate the payload
	// immediately after ingesting an event
	BodyFunction *string `json:"body_function"`

	// Function is a javascript function used to mutate the headers
	// immediately after ingesting an event
	HeaderFunction *string `json:"header_function"`
}

func (us *UpdateSource) Validate() error {
	if !util.IsStringEmpty(string(us.Provider)) {
		if !us.Provider.IsValid() {
			return errors.New("please provide a valid source provider")
		}

		var name string
		if us.Name != nil {
			name = *us.Name
		}

		if err := validateSourceForProvider(&CreateSource{
			Name:     name,
			Type:     us.Type,
			Provider: us.Provider,
			Verifier: us.Verifier,
		}); err != nil {
			return err
		}
	}

	if err := util.Validate(us); err != nil {
		return err
	}

	if err := validateSourceVerifier(us.Verifier); err != nil {
		return err
	}

	if err := validateIdempotencyKeyFormat(us.IdempotencyKeys); err != nil {
		return err
	}

	if us.EventTypeLocation != nil {
		if err := validateEventTypeLocation(*us.EventTypeLocation); err != nil {
			return err
		}

		if err := validateEventTypeLocationVerifierCompatibility(us.Provider, us.Verifier.Type, *us.EventTypeLocation); err != nil {
			return err
		}
	}

	return nil
}

type QueryListSource struct {
	// The source type e.g. http, pub_sub
	Type string `json:"type" example:"http"`
	// The custom source provider e.g. twitter, shopify
	Provider string `json:"provider" example:"twitter"`
	Pageable
}

type Pageable struct {
	// Sort order, values are `ASC` or `DESC`, defaults to `DESC`
	Sort string `json:"sort"  example:"ASC | DESC"`

	// The number of items to return per page
	PerPage int `json:"perPage" example:"20"`

	Direction datastore.PageDirection `json:"direction"`

	// A pagination cursor to fetch the previous page of a list
	PrevCursor string `json:"prev_page_cursor" example:"01H0JATTVCXZK8FRDX1M1JN3QY"`

	// A pagination cursor to fetch the next page of a list
	NextCursor string `json:"next_page_cursor" example:"01H0JA5MEES38RRK3HTEJC647K"`
}

type QueryListSourceResponse struct {
	datastore.Pageable
	*datastore.SourceFilter
}

func (ls *QueryListSource) Transform(r *http.Request) *QueryListSourceResponse {
	return &QueryListSourceResponse{
		Pageable: m.GetPageableFromContext(r.Context()),
		SourceFilter: &datastore.SourceFilter{
			Query:    r.URL.Query().Get("q"),
			Type:     r.URL.Query().Get("type"),
			Provider: r.URL.Query().Get("provider"),
		},
	}
}

type CustomResponse struct {
	Body        string `json:"body"`
	ContentType string `json:"content_type"`
}

type UpdateCustomResponse struct {
	Body        *string `json:"body" extensions:"x-nullable"`
	ContentType *string `json:"content_type" extensions:"x-nullable"`
}

type VerifierConfig struct {
	Type      datastore.VerifierType `json:"type,omitempty" validate:"required" valid:"supported_verifier~please provide a valid verifier type"`
	HMac      *HMac                  `json:"hmac" validate:"optional"`
	BasicAuth *BasicAuth             `json:"basic_auth" validate:"optional"`
	ApiKey    *ApiKey                `json:"api_key" validate:"optional"`
}

func (vc *VerifierConfig) Transform() *datastore.VerifierConfig {
	if vc == nil {
		return nil
	}

	return &datastore.VerifierConfig{
		Type:      vc.Type,
		HMac:      vc.HMac.transform(),
		BasicAuth: vc.BasicAuth.transform(),
		ApiKey:    vc.ApiKey.transform(),
	}
}

type HMac struct {
	Header   string                 `json:"header" valid:"required" validate:"required"`
	Hash     string                 `json:"hash" valid:"supported_hash,required" validate:"required"`
	Secret   string                 `json:"secret" valid:"required" validate:"required"`
	Encoding datastore.EncodingType `json:"encoding" valid:"supported_encoding~please provide a valid encoding type,required" validate:"required"`
}

func (hm *HMac) transform() *datastore.HMac {
	if hm == nil {
		return nil
	}

	return &datastore.HMac{
		Header:   hm.Header,
		Hash:     hm.Hash,
		Secret:   hm.Secret,
		Encoding: hm.Encoding,
	}
}

type BasicAuth struct {
	UserName string `json:"username" valid:"required" validate:"required"`
	Password string `json:"password" valid:"required" validate:"required"`
}

func (ba *BasicAuth) transform() *datastore.BasicAuth {
	if ba == nil {
		return nil
	}

	return &datastore.BasicAuth{
		UserName: ba.UserName,
		Password: ba.Password,
	}
}

type ApiKey struct {
	HeaderValue string `json:"header_value" valid:"required" validate:"required"`
	HeaderName  string `json:"header_name" valid:"required" validate:"required"`
}

func (ak *ApiKey) transform() *datastore.ApiKey {
	if ak == nil {
		return nil
	}

	return &datastore.ApiKey{
		HeaderValue: ak.HeaderValue,
		HeaderName:  ak.HeaderName,
	}
}

type PubSubConfig struct {
	Type    datastore.PubSubType `json:"type"`
	Workers int                  `json:"workers"`
	Sqs     *SQSPubSubConfig     `json:"sqs"`
	Google  *GooglePubSubConfig  `json:"google"`
	Kafka   *KafkaPubSubConfig   `json:"kafka"`
	Amqp    *AmqpPubSubconfig    `json:"amqp"`
}

func (pc *PubSubConfig) Transform() *datastore.PubSubConfig {
	if pc == nil {
		return nil
	}

	return &datastore.PubSubConfig{
		Type:    pc.Type,
		Workers: pc.Workers,
		Sqs:     pc.Sqs.transform(),
		Google:  pc.Google.transform(),
		Kafka:   pc.Kafka.transform(),
		Amqp:    pc.Amqp.transform(),
	}
}

type SQSPubSubConfig struct {
	AccessKeyID   string `json:"access_key_id"`
	SecretKey     string `json:"secret_key"`
	DefaultRegion string `json:"default_region"`
	QueueName     string `json:"queue_name"`
}

func (sc *SQSPubSubConfig) transform() *datastore.SQSPubSubConfig {
	if sc == nil {
		return nil
	}

	return &datastore.SQSPubSubConfig{
		AccessKeyID:   sc.AccessKeyID,
		SecretKey:     sc.SecretKey,
		DefaultRegion: sc.DefaultRegion,
		QueueName:     sc.QueueName,
	}
}

type GooglePubSubConfig struct {
	SubscriptionID string `json:"subscription_id"`
	// encoding/json marshals []byte as a base64 string on the wire.
	ServiceAccount []byte `json:"service_account" swaggertype:"string" format:"byte"`
	ProjectID      string `json:"project_id"`
}

func (gc *GooglePubSubConfig) transform() *datastore.GooglePubSubConfig {
	if gc == nil {
		return nil
	}

	return &datastore.GooglePubSubConfig{
		SubscriptionID: gc.SubscriptionID,
		ServiceAccount: gc.ServiceAccount,
		ProjectID:      gc.ProjectID,
	}
}

type KafkaPubSubConfig struct {
	Brokers         []string   `json:"brokers"`
	ConsumerGroupID string     `json:"consumer_group_id"`
	TopicName       string     `json:"topic_name"`
	Auth            *KafkaAuth `json:"auth"`
}

type AmqpPubSubconfig struct {
	Schema             string        `json:"schema"`
	Host               string        `json:"host"`
	Port               string        `json:"port"`
	Auth               *AmqpAuth     `json:"auth"`
	Queue              string        `json:"queue"`
	Vhost              *string       `json:"vhost"`
	BoundExchange      *AmqpExchange `json:"bindExchange"`
	DeadLetterExchange *string       `json:"deadLetterExchange"`
}

type AmqpAuth struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

type AmqpExchange struct {
	Exchange   *string `json:"exchange"`
	RoutingKey *string `json:"routingKey"`
}

func (ac *AmqpPubSubconfig) transform() *datastore.AmqpPubSubConfig {
	if ac == nil {
		return nil
	}

	bind := AmqpExchange{
		Exchange:   nil,
		RoutingKey: nil,
	}

	if ac.BoundExchange != nil {
		bind = *ac.BoundExchange
	}

	return &datastore.AmqpPubSubConfig{
		Schema:             ac.Schema,
		Host:               ac.Host,
		Port:               ac.Port,
		Queue:              ac.Queue,
		Vhost:              ac.Vhost,
		BoundExchange:      bind.Exchange,
		RoutingKey:         *bind.RoutingKey,
		Auth:               (*datastore.AmqpCredentials)(ac.Auth),
		DeadLetterExchange: ac.DeadLetterExchange,
	}
}

func (kc *KafkaPubSubConfig) transform() *datastore.KafkaPubSubConfig {
	if kc == nil {
		return nil
	}

	return &datastore.KafkaPubSubConfig{
		Brokers:         kc.Brokers,
		ConsumerGroupID: kc.ConsumerGroupID,
		TopicName:       kc.TopicName,
		Auth:            kc.Auth.transform(),
	}
}

type KafkaAuth struct {
	Type     string `json:"type"`
	Hash     string `json:"hash"`
	Username string `json:"username"`
	Password string `json:"password"`
	TLS      bool   `json:"tls"`
}

func (ka *KafkaAuth) transform() *datastore.KafkaAuth {
	if ka == nil {
		return nil
	}

	return &datastore.KafkaAuth{
		Type:     ka.Type,
		Username: ka.Username,
		Password: ka.Password,
		Hash:     ka.Hash,
		TLS:      ka.TLS,
	}
}

type SourceResponse struct {
	*datastore.Source
	RedactCredentials bool `json:"-"`
}

func (sr SourceResponse) MarshalJSON() ([]byte, error) {
	if sr.Source == nil || !sr.RedactCredentials {
		return json.Marshal(sr.Source)
	}
	source := *sr.Source
	if source.Verifier != nil {
		verifier := *source.Verifier
		if verifier.HMac != nil {
			hmac := *verifier.HMac
			hmac.Secret = ""
			verifier.HMac = &hmac
		}
		if verifier.BasicAuth != nil {
			basic := *verifier.BasicAuth
			basic.Password = ""
			verifier.BasicAuth = &basic
		}
		if verifier.ApiKey != nil {
			key := *verifier.ApiKey
			key.HeaderValue = ""
			verifier.ApiKey = &key
		}
		source.Verifier = &verifier
	}
	if source.PubSub != nil {
		pubsub := *source.PubSub
		if pubsub.Sqs != nil {
			sqs := *pubsub.Sqs
			sqs.AccessKeyID, sqs.SecretKey = "", ""
			pubsub.Sqs = &sqs
		}
		if pubsub.Google != nil {
			google := *pubsub.Google
			google.ServiceAccount = nil
			pubsub.Google = &google
		}
		if pubsub.Kafka != nil {
			kafka := *pubsub.Kafka
			if kafka.Auth != nil {
				auth := *kafka.Auth
				auth.Password = ""
				kafka.Auth = &auth
			}
			pubsub.Kafka = &kafka
		}
		if pubsub.Amqp != nil {
			amqp := *pubsub.Amqp
			if amqp.Auth != nil {
				auth := *amqp.Auth
				auth.Password = ""
				amqp.Auth = &auth
			}
			pubsub.Amqp = &amqp
		}
		source.PubSub = &pubsub
	}
	return json.Marshal(&source)
}
