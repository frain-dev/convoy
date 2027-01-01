package services

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gopkg.in/guregu/null.v4"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/mocks"
	"github.com/frain-dev/convoy/util"
)

func provideCreateFanoutEventService(ctrl *gomock.Controller, event *models.FanoutEvent, project *datastore.Project) *CreateFanoutEventService {
	return &CreateFanoutEventService{
		EndpointRepo:   mocks.NewMockEndpointRepository(ctrl),
		EventRepo:      mocks.NewMockEventRepository(ctrl),
		PortalLinkRepo: mocks.NewMockPortalLinkRepository(ctrl),
		Queue:          mocks.NewMockQueuer(ctrl),
		Logger:         mocks.NewMockLogger(ctrl),
		NewMessage:     event,
		Project:        project,
	}
}

func TestCreateFanoutEventService_Run(t *testing.T) {
	ctx := context.Background()

	type args struct {
		ctx        context.Context
		newMessage *models.FanoutEvent
		g          *datastore.Project
	}

	tests := []struct {
		name       string
		dbFn       func(es *CreateFanoutEventService)
		args       args
		wantEvent  *datastore.Event
		wantErr    bool
		wantErrMsg string
	}{
		{
			name: "should_create_fanout_event_for_multiple_endpoints",
			dbFn: func(es *CreateFanoutEventService) {
				a, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				a.EXPECT().FetchEndpointIDsByOwnerID(gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return([]string{"123", "12345"}, nil)
				eq, _ := es.Queue.(*mocks.MockQueuer)
				eq.EXPECT().Write(gomock.Any(), convoy.CreateEventProcessor, convoy.CreateEventQueue, gomock.Any()).
					Times(1).Return(nil)
				ml, _ := es.Logger.(*mocks.MockLogger)
				ml.EXPECT().DebugContext(gomock.Any(), "endpoint lookup completed", "duration", gomock.Any(), "endpoints", gomock.Any()).Times(1)
				ml.EXPECT().DebugContext(gomock.Any(), "event written to queue", "duration", gomock.Any()).Times(1)
				ml.EXPECT().InfoContext(gomock.Any(), "fanout service timing breakdown", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)
			},
			args: args{
				ctx: ctx,
				newMessage: &models.FanoutEvent{
					OwnerID:   "12345",
					EventType: "payment.created",
					Data:      bytes.NewBufferString(`{"name":"convoy"}`).Bytes(),
				},
				g: &datastore.Project{
					UID:  "abc",
					Name: "test_project",
					Config: &datastore.ProjectConfig{
						Strategy: &datastore.StrategyConfiguration{
							Type:       "linear",
							Duration:   1000,
							RetryCount: 10,
						},
						Signature:     &datastore.SignatureConfiguration{},
						ReplayAttacks: false,
					},
				},
			},
			wantEvent: &datastore.Event{
				EventType: datastore.EventType("payment.created"),
				Raw:       `{"name":"convoy"}`,
				Data:      bytes.NewBufferString(`{"name":"convoy"}`).Bytes(),
				Endpoints: []string{"123", "12345"},
				ProjectID: "abc",
			},
		},

		{
			name: "should_create_fanout_event_for_owner_id_tied_to_a_portal_link",
			dbFn: func(es *CreateFanoutEventService) {
				a, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				a.EXPECT().FetchEndpointIDsByOwnerID(gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return([]string{}, nil)

				p, _ := es.PortalLinkRepo.(*mocks.MockPortalLinkRepository)
				p.EXPECT().GetPortalLinkByOwnerID(gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return(&datastore.PortalLink{UID: "12345"}, nil)

				eq, _ := es.Queue.(*mocks.MockQueuer)
				eq.EXPECT().Write(gomock.Any(), convoy.CreateEventProcessor, convoy.CreateEventQueue, gomock.Any()).
					Times(1).Return(nil)

				ml, _ := es.Logger.(*mocks.MockLogger)
				ml.EXPECT().DebugContext(gomock.Any(), "endpoint lookup completed", "duration", gomock.Any(), "endpoints", gomock.Any()).Times(1)
				ml.EXPECT().DebugContext(gomock.Any(), "portal link lookup completed", "duration", gomock.Any(), "found", gomock.Any()).Times(1)
				ml.EXPECT().DebugContext(gomock.Any(), "event written to queue", "duration", gomock.Any()).Times(1)
				ml.EXPECT().InfoContext(gomock.Any(), "fanout service timing breakdown", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)
			},
			args: args{
				ctx: ctx,
				newMessage: &models.FanoutEvent{
					OwnerID:   "12345",
					EventType: "payment.created",
					Data:      bytes.NewBufferString(`{"name":"convoy"}`).Bytes(),
				},
				g: &datastore.Project{
					UID:  "abc",
					Name: "test_project",
					Config: &datastore.ProjectConfig{
						Strategy: &datastore.StrategyConfiguration{
							Type:       "linear",
							Duration:   1000,
							RetryCount: 10,
						},
						Signature:     &datastore.SignatureConfiguration{},
						ReplayAttacks: false,
					},
				},
			},
			wantEvent: &datastore.Event{
				EventType: datastore.EventType("payment.created"),
				Raw:       `{"name":"convoy"}`,
				Data:      bytes.NewBufferString(`{"name":"convoy"}`).Bytes(),
				Endpoints: []string{},
				ProjectID: "abc",
			},
		},

		{
			name: "should_not_error_for_empty_endpoints",
			dbFn: func(es *CreateFanoutEventService) {
				a, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				a.EXPECT().FetchEndpointIDsByOwnerID(gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return([]string{}, nil)
				p, _ := es.PortalLinkRepo.(*mocks.MockPortalLinkRepository)
				p.EXPECT().GetPortalLinkByOwnerID(gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return(&datastore.PortalLink{UID: "12345"}, nil)
				eq, _ := es.Queue.(*mocks.MockQueuer)
				eq.EXPECT().Write(gomock.Any(), convoy.CreateEventProcessor, convoy.CreateEventQueue, gomock.Any()).
					Times(1).Return(nil)
				ml, _ := es.Logger.(*mocks.MockLogger)
				ml.EXPECT().DebugContext(gomock.Any(), "endpoint lookup completed", "duration", gomock.Any(), "endpoints", gomock.Any()).Times(1)
				ml.EXPECT().DebugContext(gomock.Any(), "portal link lookup completed", "duration", gomock.Any(), "found", gomock.Any()).Times(1)
				ml.EXPECT().DebugContext(gomock.Any(), "event written to queue", "duration", gomock.Any()).Times(1)
				ml.EXPECT().InfoContext(gomock.Any(), "fanout service timing breakdown", gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(1)
			},
			args: args{
				ctx: ctx,
				newMessage: &models.FanoutEvent{
					OwnerID:   "12345",
					EventType: "payment.created",
					Data:      bytes.NewBufferString(`{"name":"convoy"}`).Bytes(),
				},
				g: &datastore.Project{
					UID:  "abc",
					Name: "test_project",
					Config: &datastore.ProjectConfig{
						Strategy: &datastore.StrategyConfiguration{
							Type:       "linear",
							Duration:   1000,
							RetryCount: 10,
						},
						Signature:     &datastore.SignatureConfiguration{},
						ReplayAttacks: false,
					},
				},
			},
			wantEvent: &datastore.Event{
				EventType: datastore.EventType("payment.created"),
				Raw:       `{"name":"convoy"}`,
				Data:      bytes.NewBufferString(`{"name":"convoy"}`).Bytes(),
				Endpoints: []string{},
				ProjectID: "abc",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			err := config.LoadConfig("./testdata/basic-config.json")
			require.NoError(t, err)

			es := provideCreateFanoutEventService(ctrl, tc.args.newMessage, tc.args.g)
			require.NoError(t, err)

			// Arrange Expectations
			if tc.dbFn != nil {
				tc.dbFn(es)
			}

			event, err := es.Run(tc.args.ctx)
			if tc.wantErr {
				require.NotNil(t, err)
				require.Equal(t, tc.wantErrMsg, err.(*ServiceError).Error())
				return
			}

			require.Nil(t, err)
			require.NotEmpty(t, event.UID)
			require.Empty(t, event.CreatedAt)
			require.Empty(t, event.UpdatedAt)
			require.Empty(t, event.DeletedAt)

			stripVariableFields(t, "event", event)

			if len(tc.wantEvent.Endpoints) > 0 {
				m1 := tc.wantEvent.Endpoints[0]
				m2 := event.Endpoints[0]

				tc.wantEvent.Endpoints[0], event.Endpoints[0] = "", ""
				require.Equal(t, m1, m2)
			}

			event.AcknowledgedAt = null.Time{}

			event.Raw = string(event.Data)

			require.Equal(t, tc.wantEvent, event)
		})
	}
}

func TestCreateFanoutEventService_Run_QueueWriteFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	require.NoError(t, config.LoadConfig("./testdata/basic-config.json"))

	es := provideCreateFanoutEventService(ctrl, &models.FanoutEvent{
		OwnerID:   "12345",
		EventType: "payment.created",
		Data:      []byte(`{"name":"convoy"}`),
	}, &datastore.Project{
		UID: "abc",
		Config: &datastore.ProjectConfig{
			Strategy: &datastore.StrategyConfiguration{Type: "linear", Duration: 1000, RetryCount: 10},
		},
	})
	a, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
	a.EXPECT().FetchEndpointIDsByOwnerID(gomock.Any(), gomock.Any(), gomock.Any()).
		Times(1).Return([]string{"123"}, nil)
	q, _ := es.Queue.(*mocks.MockQueuer)
	q.EXPECT().Write(gomock.Any(), convoy.CreateEventProcessor, convoy.CreateEventQueue, gomock.Any()).
		Times(1).Return(errors.New("queue unreachable"))
	ml, _ := es.Logger.(*mocks.MockLogger)
	ml.EXPECT().DebugContext(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	ml.EXPECT().ErrorContext(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	ml.EXPECT().ErrorContext(gomock.Any(), gomock.Any()).AnyTimes()

	_, err := es.Run(context.Background())

	var se *util.ServiceError
	require.ErrorAs(t, err, &se)
	require.Equal(t, http.StatusInternalServerError, se.ErrCode())
	require.Equal(t, "failed to queue event", err.Error())
	require.Equal(t, http.StatusInternalServerError, util.NewServiceErrResponse(err).Response.StatusCode)
}
