package services

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/mocks"
	"github.com/frain-dev/convoy/queue"
	"github.com/frain-dev/convoy/util"
)

// scheduledAt is the update time the mocked ScheduleEventDelivery returns, which
// RestoreEventDeliveryStatus has to receive back.
var scheduledAt = time.Date(2027, time.January, 1, 12, 0, 0, 0, time.UTC)

func provideRetryEventDeliveryService(ctrl *gomock.Controller, eventDelivery *datastore.EventDelivery, project *datastore.Project) *RetryEventDeliveryService {
	return &RetryEventDeliveryService{
		EventDeliveryRepo: mocks.NewMockEventDeliveryRepository(ctrl),
		EndpointRepo:      mocks.NewMockEndpointRepository(ctrl),
		Queue:             mocks.NewMockQueuer(ctrl),
		EventDelivery:     eventDelivery,
		Project:           project,
	}
}

func TestRetryEventDeliveryService_Run(t *testing.T) {
	ctx := context.Background()
	type args struct {
		ctx           context.Context
		eventDelivery *datastore.EventDelivery
		g             *datastore.Project
	}
	tests := []struct {
		name       string
		dbFn       func(es *RetryEventDeliveryService)
		args       args
		wantErr    bool
		wantErrMsg string
	}{
		{
			name: "should_retry_event_delivery",
			dbFn: func(es *RetryEventDeliveryService) {
				a, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				a.EXPECT().FindEndpointByID(gomock.Any(), gomock.Any(), "abc").
					Times(1).Return(&datastore.Endpoint{Status: datastore.ActiveEndpointStatus}, nil)

				ed, _ := es.EventDeliveryRepo.(*mocks.MockEventDeliveryRepository)
				ed.EXPECT().ScheduleEventDelivery(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(scheduledAt, nil)

				q, _ := es.Queue.(*mocks.MockQueuer)
				q.EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return(nil)
			},
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.FailureEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
		},
		{
			name: "should_error_for_success_status",
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.SuccessEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "event already sent",
		},
		{
			name: "should_retry_event_delivery",
			dbFn: func(es *RetryEventDeliveryService) {
				er, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				er.EXPECT().FindEndpointByID(gomock.Any(), gomock.Any(), "abc").
					Times(1).Return(&datastore.Endpoint{Status: datastore.ActiveEndpointStatus}, nil)

				ed, _ := es.EventDeliveryRepo.(*mocks.MockEventDeliveryRepository)
				ed.EXPECT().ScheduleEventDelivery(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(scheduledAt, nil)

				q, _ := es.Queue.(*mocks.MockQueuer)
				q.EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
					Times(1).Return(nil)
			},
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.FailureEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
		},
		{
			name: "should_error_for_success_status",
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.SuccessEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "event already sent",
		},
		{
			name: "should_error_for_retry_status",
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.RetryEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "cannot resend event that did not fail previously",
		},
		{
			name: "should_error_for_processing_status",
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.ProcessingEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "cannot resend event that did not fail previously",
		},
		{
			name: "should_error_for_scheduled_status",
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.ScheduledEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "cannot resend event that did not fail previously",
		},
		{
			name: "should_fail_to_find_subscription",
			dbFn: func(es *RetryEventDeliveryService) {
				s, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				s.EXPECT().FindEndpointByID(gomock.Any(), gomock.Any(), "abc").
					Times(1).Return(nil, datastore.ErrEndpointNotFound)
			},
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.FailureEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "endpoint not found",
		},
		{
			name: "should_fail_to_retry_event_delivery_with_inactive_endpoint",
			dbFn: func(es *RetryEventDeliveryService) {
				s, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				s.EXPECT().FindEndpointByID(gomock.Any(), gomock.Any(), "abc").
					Times(1).Return(&datastore.Endpoint{
					Status: datastore.InactiveEndpointStatus,
				}, nil)
			},
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.FailureEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "the endpoint is currently inactive",
		},
		{
			name: "should_fail_to_retry_event_delivery_with_paused_endpoint",
			dbFn: func(es *RetryEventDeliveryService) {
				s, _ := es.EndpointRepo.(*mocks.MockEndpointRepository)
				s.EXPECT().FindEndpointByID(gomock.Any(), gomock.Any(), "abc").
					Times(1).Return(&datastore.Endpoint{
					Status: datastore.PausedEndpointStatus,
				}, nil)
			},
			args: args{
				ctx: ctx,
				eventDelivery: &datastore.EventDelivery{
					UID:    "123",
					Status: datastore.FailureEventStatus,
				},
				g: &datastore.Project{UID: "abc"},
			},
			wantErr:    true,
			wantErrMsg: "the endpoint is currently paused",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			err := config.LoadConfig("./testdata/basic-config.json")
			require.NoError(t, err)

			es := provideRetryEventDeliveryService(ctrl, tc.args.eventDelivery, tc.args.g)

			if tc.dbFn != nil {
				tc.dbFn(es)
			}

			err = es.Run(tc.args.ctx)
			if tc.wantErr {
				require.NotNil(t, err)
				require.Equal(t, tc.wantErrMsg, err.(*ServiceError).Error())
				return
			}

			require.Nil(t, err)
		})
	}
}

func TestRetryEventDeliveryService_Run_QueueWriteFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	es := provideRetryEventDeliveryService(ctrl, &datastore.EventDelivery{
		UID:    "123",
		Status: datastore.FailureEventStatus,
	}, &datastore.Project{UID: "abc"})
	es.Logger = mocks.NewMockLogger(ctrl)

	es.EndpointRepo.(*mocks.MockEndpointRepository).EXPECT().FindEndpointByID(gomock.Any(), gomock.Any(), gomock.Any()).
		Return(&datastore.Endpoint{Status: datastore.ActiveEndpointStatus}, nil)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ed := es.EventDeliveryRepo.(*mocks.MockEventDeliveryRepository)
	gomock.InOrder(
		ed.EXPECT().ScheduleEventDelivery(gomock.Any(), "abc", es.EventDelivery.UID, datastore.FailureEventStatus).Return(scheduledAt, nil),
		es.Queue.(*mocks.MockQueuer).EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
			DoAndReturn(func(context.Context, convoy.TaskName, convoy.QueueName, *queue.Job) error {
				cancel()
				return errors.New("queue down")
			}),
		// The previous status is restored even if the request is already cancelled.
		ed.EXPECT().RestoreEventDeliveryStatus(gomock.Any(), "abc", es.EventDelivery.UID, datastore.FailureEventStatus, scheduledAt).
			DoAndReturn(func(ctx context.Context, _, _ string, _ datastore.EventDeliveryStatus, _ time.Time) error {
				return ctx.Err()
			}),
	)
	es.Logger.(*mocks.MockLogger).EXPECT().ErrorContext(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	es.Logger.(*mocks.MockLogger).EXPECT().ErrorContext(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()

	err := es.Run(ctx)

	var se *util.ServiceError
	require.True(t, errors.As(err, &se))
	require.Equal(t, http.StatusInternalServerError, se.ErrCode())
	require.Equal(t, datastore.FailureEventStatus, es.EventDelivery.Status)
}
