package services

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/oklog/ulid/v2"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy"
	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/mocks"
	"github.com/frain-dev/convoy/util"
)

func provideCreateBroadcastEventService(ctrl *gomock.Controller, de *models.BroadcastEvent, project *datastore.Project) *CreateBroadcastEventService {
	return &CreateBroadcastEventService{
		Queue:          mocks.NewMockQueuer(ctrl),
		BroadcastEvent: de,
		Project:        project,
	}
}

func TestCreateBroadcastEventService_Run(t *testing.T) {
	ctx := context.Background()
	type args struct {
		ctx          context.Context
		dynamicEvent *models.BroadcastEvent
		g            *datastore.Project
	}
	tests := []struct {
		name        string
		dbFn        func(es *CreateBroadcastEventService)
		args        args
		wantErr     bool
		wantErrCode int
		wantErrMsg  string
	}{
		{
			name: "should_create_broadcast_event",
			dbFn: func(es *CreateBroadcastEventService) {
				q, _ := es.Queue.(*mocks.MockQueuer)
				q.EXPECT().Write(gomock.Any(), convoy.CreateBroadcastEventProcessor, convoy.CreateEventQueue, gomock.Any()).Times(1).Return(nil)
			},
			args: args{
				ctx: ctx,
				dynamicEvent: &models.BroadcastEvent{
					EventType:      "*",
					ProjectID:      "",
					Data:           []byte(`{"name":"daniel"}`),
					CustomHeaders:  nil,
					IdempotencyKey: "",
				},
				g: &datastore.Project{UID: "12345"},
			},
			wantErr: false,
		},
		{
			name: "should_error_for_nil_project",
			dbFn: func(es *CreateBroadcastEventService) {},
			args: args{
				ctx:          ctx,
				dynamicEvent: &models.BroadcastEvent{},
				g:            nil,
			},
			wantErr:     true,
			wantErrCode: http.StatusBadRequest,
			wantErrMsg:  "an error occurred while creating broadcast event - invalid project",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			err := config.LoadConfig("./testdata/basic-config.json")
			require.NoError(t, err)

			es := provideCreateBroadcastEventService(ctrl, tc.args.dynamicEvent, tc.args.g)

			if tc.dbFn != nil {
				tc.dbFn(es)
			}

			err = es.Run(tc.args.ctx)
			if tc.wantErr {
				require.NotNil(t, err)
				require.Equal(t, tc.wantErrMsg, err.Error())
				return
			}

			require.Nil(t, err)
			require.NotEmpty(t, es.BroadcastEvent.EventID)
			_, parseErr := ulid.Parse(es.BroadcastEvent.EventID)
			require.NoError(t, parseErr)
		})
	}
}

func TestCreateBroadcastEventService_Run_QueueWriteFails(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	require.NoError(t, config.LoadConfig("./testdata/basic-config.json"))

	es := provideCreateBroadcastEventService(ctrl, &models.BroadcastEvent{
		EventType: "*",
		Data:      []byte(`{"name":"daniel"}`),
	}, &datastore.Project{UID: "12345"})
	logger := mocks.NewMockLogger(ctrl)
	logger.EXPECT().ErrorContext(gomock.Any(), gomock.Any(), gomock.Any()).AnyTimes()
	es.Logger = logger
	q, _ := es.Queue.(*mocks.MockQueuer)
	q.EXPECT().Write(gomock.Any(), convoy.CreateBroadcastEventProcessor, convoy.CreateEventQueue, gomock.Any()).
		Times(1).Return(errors.New("queue unreachable"))

	err := es.Run(context.Background())

	var se *util.ServiceError
	require.ErrorAs(t, err, &se)
	require.Equal(t, http.StatusInternalServerError, se.ErrCode())
	require.Equal(t, "failed to queue event", err.Error())
	require.Equal(t, http.StatusInternalServerError, util.NewServiceErrResponse(err).Response.StatusCode)
}
