package services

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/auth/realm/jwt"
	"github.com/frain-dev/convoy/config"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/mocks"
	"github.com/frain-dev/convoy/util"
)

func provideRegisterUserService(ctrl *gomock.Controller, t *testing.T, baseUrl string, loginUser *models.RegisterUser) *RegisterUserService {
	configuration, err := config.Get()
	require.NoError(t, err)

	c := mocks.NewMockCache(ctrl)
	return NewRegisterUserService(
		mocks.NewMockUserRepository(ctrl),
		mocks.NewMockOrganisationRepository(ctrl),
		mocks.NewMockOrganisationMemberRepository(ctrl),
		mocks.NewMockQueuer(ctrl),
		jwt.NewJwt(&configuration.Auth.Jwt, c),
		mocks.NewMockConfigurationRepository(ctrl),
		mocks.NewMockLicenser(ctrl),
		baseUrl,
		loginUser,
		nil,
	)
}

func TestRegisterUserService_Run(t *testing.T) {
	ctx := context.Background()

	type args struct {
		ctx  context.Context
		user *models.RegisterUser
	}

	tests := []struct {
		name       string
		args       args
		wantUser   *datastore.User
		dbFn       func(u *RegisterUserService)
		wantConfig bool
		wantErr    bool
		wantErrMsg string
	}{
		{
			name:       "should_register_user",
			wantConfig: true,
			args: args{
				ctx: ctx,
				user: &models.RegisterUser{
					FirstName:        "test",
					LastName:         "test",
					Email:            "test@test.com",
					Password:         "123456",
					OrganisationName: "test",
				},
			},
			wantUser: &datastore.User{
				UID:       "12345",
				FirstName: "test",
				LastName:  "test",
				Email:     "test@test.com",
			},
			dbFn: func(u *RegisterUserService) {
				us, _ := u.UserRepo.(*mocks.MockUserRepository)
				configRepo, _ := u.ConfigRepo.(*mocks.MockConfigurationRepository)
				orgRepo, _ := u.OrgRepo.(*mocks.MockOrganisationRepository)
				orgMemberRepo, _ := u.OrgMemberRepo.(*mocks.MockOrganisationMemberRepository)
				queue, _ := u.Queue.(*mocks.MockQueuer)

				configRepo.EXPECT().LoadConfiguration(gomock.Any()).Times(1).Return(&datastore.Configuration{
					UID:             "12345",
					IsSignupEnabled: true,
				}, nil)

				us.EXPECT().CreateUser(gomock.Any(), gomock.Any()).Times(1).Return(nil)

				orgRepo.EXPECT().CreateOrganisation(gomock.Any(), gomock.Any()).Times(1).Return(nil)
				orgMemberRepo.EXPECT().CreateOrganisationMember(gomock.Any(), gomock.Any()).Times(1).Return(nil)

				queue.EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any())

				licenser, _ := u.Licenser.(*mocks.MockLicenser)
				licenser.EXPECT().CheckOrgLimit(gomock.Any()).Times(1).Return(true, nil)
				licenser.EXPECT().CheckUserLimit(gomock.Any()).Times(1).Return(true, nil)
				licenser.EXPECT().IsMultiUserMode(gomock.Any()).Times(1).Return(true, nil)
			},
		},
		{
			name:       "should_not_register_user_when_cannot_create_user",
			wantConfig: true,
			args: args{
				ctx: ctx,
				user: &models.RegisterUser{
					FirstName:        "test",
					LastName:         "test",
					Email:            "test@test.com",
					Password:         "123456",
					OrganisationName: "test",
				},
			},
			wantUser: &datastore.User{
				UID:       "12345",
				FirstName: "test",
				LastName:  "test",
				Email:     "test@test.com",
			},
			dbFn: func(u *RegisterUserService) {
				licenser, _ := u.Licenser.(*mocks.MockLicenser)
				licenser.EXPECT().CheckUserLimit(gomock.Any()).Times(1).Return(false, nil)
			},
			wantErr:    true,
			wantErrMsg: ErrUserLimit.Error(),
		},

		{
			name:       "should_fail_to_load_config",
			wantConfig: true,
			args: args{
				ctx: ctx,
				user: &models.RegisterUser{
					FirstName:        "test",
					LastName:         "test",
					Email:            "test@test.com",
					Password:         "123456",
					OrganisationName: "test",
				},
			},
			dbFn: func(u *RegisterUserService) {
				licenser, _ := u.Licenser.(*mocks.MockLicenser)
				licenser.EXPECT().CheckUserLimit(gomock.Any()).Times(1).Return(true, nil)

				configRepo, _ := u.ConfigRepo.(*mocks.MockConfigurationRepository)
				configRepo.EXPECT().LoadConfiguration(gomock.Any()).Times(1).Return(nil, errors.New("failed"))
			},
			wantErr:    true,
			wantErrMsg: "failed to load configuration",
		},
		{
			name:       "should_proceed_with_config_not_found",
			wantConfig: true,
			args: args{
				ctx: ctx,
				user: &models.RegisterUser{
					FirstName:        "test",
					LastName:         "test",
					Email:            "test@test.com",
					Password:         "123456",
					OrganisationName: "test",
				},
			},
			wantUser: &datastore.User{
				UID:       "12345",
				FirstName: "test",
				LastName:  "test",
				Email:     "test@test.com",
			},
			dbFn: func(u *RegisterUserService) {
				us, _ := u.UserRepo.(*mocks.MockUserRepository)
				configRepo, _ := u.ConfigRepo.(*mocks.MockConfigurationRepository)
				orgRepo, _ := u.OrgRepo.(*mocks.MockOrganisationRepository)
				orgMemberRepo, _ := u.OrgMemberRepo.(*mocks.MockOrganisationMemberRepository)
				queue, _ := u.Queue.(*mocks.MockQueuer)

				configRepo.EXPECT().LoadConfiguration(gomock.Any()).Times(1).Return(nil, datastore.ErrConfigNotFound)

				us.EXPECT().CreateUser(gomock.Any(), gomock.Any()).Times(1).Return(nil)

				orgRepo.EXPECT().CreateOrganisation(gomock.Any(), gomock.Any()).Times(1).Return(nil)
				orgMemberRepo.EXPECT().CreateOrganisationMember(gomock.Any(), gomock.Any()).Times(1).Return(nil)

				queue.EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any())

				licenser, _ := u.Licenser.(*mocks.MockLicenser)
				licenser.EXPECT().CheckOrgLimit(gomock.Any()).Times(1).Return(true, nil)
				licenser.EXPECT().CheckUserLimit(gomock.Any()).Times(1).Return(true, nil)
				licenser.EXPECT().IsMultiUserMode(gomock.Any()).Times(1).Return(true, nil)
			},
		},
		{
			name:       "should_not_register_user_when_registration_is_not_allowed",
			wantConfig: true,
			args: args{
				ctx: ctx,
				user: &models.RegisterUser{
					FirstName:        "test",
					LastName:         "test",
					Email:            "test@test.com",
					Password:         "123456",
					OrganisationName: "test",
				},
			},
			dbFn: func(u *RegisterUserService) {
				licenser, _ := u.Licenser.(*mocks.MockLicenser)
				licenser.EXPECT().CheckUserLimit(gomock.Any()).Times(1).Return(true, nil)

				configRepo, _ := u.ConfigRepo.(*mocks.MockConfigurationRepository)
				configRepo.EXPECT().LoadConfiguration(gomock.Any()).Times(1).Return(&datastore.Configuration{
					UID:             "12345",
					IsSignupEnabled: false,
				}, nil)
			},
			wantErr:    true,
			wantErrMsg: "user registration is disabled",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()

			if tc.wantConfig {
				err := config.LoadConfig("./testdata/Auth_Config/full-convoy.json")
				require.Nil(t, err)
			}

			u := provideRegisterUserService(ctrl, t, "localhost", tc.args.user)

			if tc.dbFn != nil {
				tc.dbFn(u)
			}

			user, token, err := u.Run(tc.args.ctx)
			if tc.wantErr {
				require.NotNil(t, err)
				require.Equal(t, tc.wantErrMsg, err.(*ServiceError).Error())
				return
			}

			require.Nil(t, err)
			require.NotEmpty(t, user.UID)
			require.NotEmpty(t, user.FirstName)

			require.NotEmpty(t, token.AccessToken)
			require.NotEmpty(t, token.RefreshToken)

			require.Equal(t, user.FirstName, tc.wantUser.FirstName)
			require.Equal(t, user.LastName, tc.wantUser.LastName)
			require.Equal(t, user.Email, tc.wantUser.Email)
		})
	}
}

func TestRegisterUserService_Run_QueueWriteFails(t *testing.T) {
	require.NoError(t, config.LoadConfig("./testdata/basic-config.json"))

	u := provideRegisterUserService(gomock.NewController(t), t, "localhost", &models.RegisterUser{
		FirstName:        "test",
		LastName:         "test",
		Email:            "test@test.com",
		Password:         "123456",
		OrganisationName: "test",
	})

	u.ConfigRepo.(*mocks.MockConfigurationRepository).EXPECT().LoadConfiguration(gomock.Any()).
		Return(&datastore.Configuration{UID: "12345", IsSignupEnabled: true}, nil)
	u.UserRepo.(*mocks.MockUserRepository).EXPECT().CreateUser(gomock.Any(), gomock.Any()).Return(nil)
	u.OrgRepo.(*mocks.MockOrganisationRepository).EXPECT().CreateOrganisation(gomock.Any(), gomock.Any()).Return(nil)
	u.OrgMemberRepo.(*mocks.MockOrganisationMemberRepository).EXPECT().CreateOrganisationMember(gomock.Any(), gomock.Any()).Return(nil)

	licenser := u.Licenser.(*mocks.MockLicenser)
	licenser.EXPECT().CheckOrgLimit(gomock.Any()).Return(true, nil)
	licenser.EXPECT().CheckUserLimit(gomock.Any()).Return(true, nil)
	licenser.EXPECT().IsMultiUserMode(gomock.Any()).Return(true, nil)

	u.Queue.(*mocks.MockQueuer).EXPECT().Write(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).
		Return(errors.New("queue down"))

	_, _, err := u.Run(context.Background())

	var se *util.ServiceError
	require.ErrorAs(t, err, &se)
	require.Equal(t, http.StatusInternalServerError, se.ErrCode())
	require.Equal(t, "failed to queue user verification email", se.Error())
}
