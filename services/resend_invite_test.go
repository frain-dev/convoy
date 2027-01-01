package services

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy/auth"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/mocks"
	"github.com/frain-dev/convoy/util"
)

func provideResendOrgMemberService(ctrl *gomock.Controller, inviteID string, user *datastore.User, org *datastore.Organisation) *ResendOrgMemberService {
	return &ResendOrgMemberService{
		Queue:        mocks.NewMockQueuer(ctrl),
		InviteRepo:   mocks.NewMockOrganisationInviteRepository(ctrl),
		InviteID:     inviteID,
		User:         user,
		Organisation: org,
	}
}

func TestResendOrgMemberService_Run(t *testing.T) {
	ctx := context.Background()
	expiry := time.Now().Add(time.Hour)

	type args struct {
		ctx          context.Context
		InviteID     string
		User         *datastore.User
		Organisation *datastore.Organisation
	}
	tests := []struct {
		name       string
		cfgPath    string
		args       args
		dbFn       func(rs *ResendOrgMemberService)
		want       *datastore.OrganisationInvite
		wantErr    bool
		wantErrMsg string
	}{
		{
			name:    "should_resend_organisation_member_invite",
			cfgPath: "./testdata/basic-convoy.json",
			args: args{
				ctx:          ctx,
				Organisation: &datastore.Organisation{UID: "123"},
				InviteID:     "abcd",
				User:         &datastore.User{},
			},
			dbFn: func(rs *ResendOrgMemberService) {
				a, _ := rs.InviteRepo.(*mocks.MockOrganisationInviteRepository)
				a.EXPECT().FetchOrganisationInviteByID(gomock.Any(), gomock.Any()).
					Times(1).Return(
					&datastore.OrganisationInvite{
						OrganisationID: "123",
						Status:         datastore.InviteStatusPending,
						ExpiresAt:      expiry,
						InviteeEmail:   "test@example.com",
						Role: auth.Role{
							Type:     auth.RoleProjectAdmin,
							Project:  "ref",
							Endpoint: "",
						},
					}, nil)

				a.EXPECT().UpdateOrganisationInvite(gomock.Any(), gomock.Any()).
					Times(1).Return(nil)

				q := rs.Queue.(*mocks.MockQueuer)
				q.EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(nil).Times(1)
			},
			want: &datastore.OrganisationInvite{
				OrganisationID: "123",
				InviteeEmail:   "test@example.com",
				Role: auth.Role{
					Type:    auth.RoleProjectAdmin,
					Project: "ref",
				},
				Status: datastore.InviteStatusPending,
			},
			wantErr: false,
		},
		{
			name:    "should_not_resend_invite_from_another_organisation",
			cfgPath: "./testdata/basic-convoy.json",
			args: args{
				ctx:          ctx,
				Organisation: &datastore.Organisation{UID: "999"},
				InviteID:     "abcd",
				User:         &datastore.User{},
			},
			dbFn: func(rs *ResendOrgMemberService) {
				a, _ := rs.InviteRepo.(*mocks.MockOrganisationInviteRepository)
				a.EXPECT().FetchOrganisationInviteByID(gomock.Any(), gomock.Any()).
					Times(1).Return(
					&datastore.OrganisationInvite{
						OrganisationID: "123",
						Status:         datastore.InviteStatusPending,
						ExpiresAt:      expiry,
						InviteeEmail:   "test@example.com",
					}, nil)

				// A foreign invite must never be mutated or re-emailed.
				a.EXPECT().UpdateOrganisationInvite(gomock.Any(), gomock.Any()).Times(0)
				q := rs.Queue.(*mocks.MockQueuer)
				q.EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Times(0)
			},
			wantErr:    true,
			wantErrMsg: "failed to fetch organisation invite by id",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := config.LoadConfig(tt.cfgPath)
			require.NoError(t, err)

			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			ri := provideResendOrgMemberService(ctrl, tt.args.InviteID, tt.args.User, tt.args.Organisation)

			// Arrange Expectations
			if tt.dbFn != nil {
				tt.dbFn(ri)
			}

			iv, err := ri.Run(tt.args.ctx)
			if tt.wantErr {
				require.NotNil(t, err)
				require.Equal(t, tt.wantErrMsg, err.(*ServiceError).Error())
				return
			}

			require.Nil(t, err)
			stripVariableFields(t, "organisation_invite", iv)
			require.Equal(t, tt.want, iv)
		})
	}
}

func TestResendOrgMemberService_Run_QueueWriteFails(t *testing.T) {
	require.NoError(t, config.LoadConfig("./testdata/basic-convoy.json"))

	ctrl := gomock.NewController(t)
	ml := mocks.NewMockLogger(ctrl)
	rs := provideResendOrgMemberService(ctrl, "abcd", &datastore.User{}, &datastore.Organisation{UID: "123"})
	rs.Logger = ml

	queueErr := errors.New("queue down")
	ir := rs.InviteRepo.(*mocks.MockOrganisationInviteRepository)
	ir.EXPECT().FetchOrganisationInviteByID(gomock.Any(), "abcd").Return(&datastore.OrganisationInvite{OrganisationID: "123"}, nil)
	ir.EXPECT().UpdateOrganisationInvite(gomock.Any(), gomock.Any()).Return(nil)
	rs.Queue.(*mocks.MockQueuer).EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(queueErr)
	ml.EXPECT().ErrorContext(gomock.Any(), gomock.Any(), "error", queueErr)

	_, err := rs.Run(context.Background())

	var se *util.ServiceError
	require.ErrorAs(t, err, &se)
	require.Equal(t, http.StatusInternalServerError, se.ErrCode())
	require.Equal(t, "failed to queue organisation invite email", se.Error())
}
