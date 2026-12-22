package organisation_members

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/frain-dev/convoy/database"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/internal/common"
	"github.com/frain-dev/convoy/internal/organisation_members/repo"
	log "github.com/frain-dev/convoy/pkg/logger"
	"github.com/frain-dev/convoy/util"
)

// Service implements the OrganisationMemberRepository using SQLc-generated queries
type Service struct {
	logger log.Logger
	repo   repo.Querier  // SQLc-generated interface
	db     *pgxpool.Pool // Connection pool
}

// Ensure Service implements datastore.OrganisationMemberRepository at compile time
var _ datastore.OrganisationMemberRepository = (*Service)(nil)

// New creates a new Organisation Member Service
func New(logger log.Logger, db database.Database) *Service {
	return &Service{
		logger: logger,
		repo:   repo.New(db.GetConn()),
		db:     db.GetConn(),
	}
}

// rowToOrganisationMember converts any SQLc-generated row struct to datastore.OrganisationMember
func rowToOrganisationMember(row interface{}) *datastore.OrganisationMember {
	var (
		id, organisationID, userID                                                         string
		roleType, roleProject, roleEndpoint                                                string
		userMetadataUserID, userMetadataFirstName, userMetadataLastName, userMetadataEmail string
		createdAt, updatedAt                                                               pgtype.Timestamptz
	)

	switch r := row.(type) {
	case repo.FetchOrganisationMemberByIDRow:
		id, organisationID, userID = r.ID, r.OrganisationID, r.UserID
		roleType = r.RoleType
		roleProject = r.RoleProject.String
		roleEndpoint = r.RoleEndpoint.String
		userMetadataUserID = r.UserMetadataUserID
		userMetadataFirstName = r.UserMetadataFirstName
		userMetadataLastName = r.UserMetadataLastName
		userMetadataEmail = r.UserMetadataEmail
		createdAt, updatedAt = r.CreatedAt, r.UpdatedAt
	case repo.FetchOrganisationMemberByUserIDRow:
		id, organisationID, userID = r.ID, r.OrganisationID, r.UserID
		roleType = r.RoleType
		roleProject = r.RoleProject.String
		roleEndpoint = r.RoleEndpoint.String
		userMetadataUserID = r.UserMetadataUserID
		userMetadataFirstName = r.UserMetadataFirstName
		userMetadataLastName = r.UserMetadataLastName
		userMetadataEmail = r.UserMetadataEmail
		createdAt, updatedAt = r.CreatedAt, r.UpdatedAt
	case repo.FetchInstanceAdminByUserIDRow:
		id, organisationID, userID = r.ID, r.OrganisationID, r.UserID
		roleType = r.RoleType
		roleProject = r.RoleProject.String
		roleEndpoint = r.RoleEndpoint.String
		userMetadataUserID = r.UserMetadataUserID
		userMetadataFirstName = r.UserMetadataFirstName
		userMetadataLastName = r.UserMetadataLastName
		userMetadataEmail = r.UserMetadataEmail
		createdAt, updatedAt = r.CreatedAt, r.UpdatedAt
	case repo.FetchAnyOrganisationAdminByUserIDRow:
		id, organisationID, userID = r.ID, r.OrganisationID, r.UserID
		roleType = r.RoleType
		roleProject = r.RoleProject.String
		roleEndpoint = r.RoleEndpoint.String
		userMetadataUserID = r.UserMetadataUserID
		userMetadataFirstName = r.UserMetadataFirstName
		userMetadataLastName = r.UserMetadataLastName
		userMetadataEmail = r.UserMetadataEmail
		createdAt, updatedAt = r.CreatedAt, r.UpdatedAt
	case repo.FetchOrganisationMembersPaginatedRow:
		id, organisationID, userID = r.ID, r.OrganisationID, r.UserID
		roleType = r.RoleType
		roleProject = common.PgTextToString(r.RoleProject)
		roleEndpoint = common.PgTextToString(r.RoleEndpoint)
		userMetadataUserID = r.UserMetadataUserID
		userMetadataFirstName = r.UserMetadataFirstName
		userMetadataLastName = r.UserMetadataLastName
		userMetadataEmail = r.UserMetadataEmail
		createdAt, updatedAt = r.CreatedAt, r.UpdatedAt
	default:
		return &datastore.OrganisationMember{}
	}

	return &datastore.OrganisationMember{
		UID:            id,
		OrganisationID: organisationID,
		UserID:         userID,
		Role:           common.ParamsToRole(roleType, roleProject, roleEndpoint),
		UserMetadata: datastore.UserMetadata{
			UserID:    userMetadataUserID,
			FirstName: userMetadataFirstName,
			LastName:  userMetadataLastName,
			Email:     userMetadataEmail,
		},
		CreatedAt: createdAt.Time,
		UpdatedAt: updatedAt.Time,
	}
}

// rowToOrganisation converts FetchUserOrganisationsPaginatedRow to datastore.Organisation
func rowToOrganisation(row repo.FetchUserOrganisationsPaginatedRow) datastore.Organisation {
	org := datastore.Organisation{
		UID:            row.ID,
		Name:           row.Name,
		OwnerID:        row.OwnerID,
		CustomDomain:   common.PgTextToNullString(row.CustomDomain),
		AssignedDomain: common.PgTextToNullString(row.AssignedDomain),
		CreatedAt:      row.CreatedAt.Time,
		UpdatedAt:      row.UpdatedAt.Time,
		DeletedAt:      common.PgTimestamptzToNullTime(row.DeletedAt),
	}
	if row.LicenseData.Valid {
		org.LicenseData = row.LicenseData.String
	}
	return org
}

// ============================================================================
// Service Implementation
// ============================================================================

// CreateOrganisationMember creates a new organisation member
func (s *Service) CreateOrganisationMember(ctx context.Context, member *datastore.OrganisationMember) error {
	if member == nil {
		return util.NewServiceError(http.StatusBadRequest, errors.New("organisation member cannot be nil"))
	}

	roleTypePg, roleProjectPg, roleEndpointPg := common.RoleToParams(member.Role)

	err := s.repo.CreateOrganisationMember(ctx, repo.CreateOrganisationMemberParams{
		ID:             common.StringToPgText(member.UID),
		OrganisationID: common.StringToPgText(member.OrganisationID),
		UserID:         common.StringToPgText(member.UserID),
		RoleType:       roleTypePg,
		RoleProject:    roleProjectPg,
		RoleEndpoint:   roleEndpointPg,
	})

	if err != nil {
		s.logger.Error("failed to create organisation member", "error", err)
		return util.NewServiceError(http.StatusInternalServerError, err)
	}

	return nil
}

// UpdateOrganisationMember updates an existing organisation member's role
func (s *Service) UpdateOrganisationMember(ctx context.Context, member *datastore.OrganisationMember) error {
	if member == nil {
		return util.NewServiceError(http.StatusBadRequest, errors.New("organisation member cannot be nil"))
	}

	roleTypePg, roleProjectPg, roleEndpointPg := common.RoleToParams(member.Role)

	err := s.repo.UpdateOrganisationMember(ctx, repo.UpdateOrganisationMemberParams{
		ID:           common.StringToPgText(member.UID),
		RoleType:     roleTypePg,
		RoleProject:  roleProjectPg,
		RoleEndpoint: roleEndpointPg,
	})

	if err != nil {
		s.logger.Error("failed to update organisation member", "error", err)
		return util.NewServiceError(http.StatusInternalServerError, err)
	}

	return nil
}

// DeleteOrganisationMember soft deletes an organisation member
func (s *Service) DeleteOrganisationMember(ctx context.Context, memberID, orgID string) error {
	err := s.repo.DeleteOrganisationMember(ctx, repo.DeleteOrganisationMemberParams{
		ID:             common.StringToPgText(memberID),
		OrganisationID: common.StringToPgText(orgID),
	})

	if err != nil {
		s.logger.Error("failed to delete organisation member", "error", err)
		return util.NewServiceError(http.StatusInternalServerError, err)
	}

	return nil
}

// FetchOrganisationMemberByID retrieves an organisation member by ID
func (s *Service) FetchOrganisationMemberByID(ctx context.Context, memberID, organisationID string) (*datastore.OrganisationMember, error) {
	row, err := s.repo.FetchOrganisationMemberByID(ctx, repo.FetchOrganisationMemberByIDParams{
		ID:             common.StringToPgText(memberID),
		OrganisationID: common.StringToPgText(organisationID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, datastore.ErrOrgMemberNotFound
		}
		s.logger.Error("failed to fetch organisation member by id", "error", err)
		return nil, util.NewServiceError(http.StatusInternalServerError, err)
	}

	member := rowToOrganisationMember(row)
	return member, nil
}

// FetchOrganisationMemberByUserID retrieves an organisation member by user ID
func (s *Service) FetchOrganisationMemberByUserID(ctx context.Context, userID, organisationID string) (*datastore.OrganisationMember, error) {
	row, err := s.repo.FetchOrganisationMemberByUserID(ctx, repo.FetchOrganisationMemberByUserIDParams{
		UserID:         common.StringToPgText(userID),
		OrganisationID: common.StringToPgText(organisationID),
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, datastore.ErrOrgMemberNotFound
		}
		s.logger.Error("failed to fetch organisation member by user id", "error", err)
		return nil, util.NewServiceError(http.StatusInternalServerError, err)
	}

	member := rowToOrganisationMember(row)
	return member, nil
}

// FetchInstanceAdminByUserID retrieves an instance admin by user ID
func (s *Service) FetchInstanceAdminByUserID(ctx context.Context, userID string) (*datastore.OrganisationMember, error) {
	row, err := s.repo.FetchInstanceAdminByUserID(ctx, common.StringToPgText(userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, datastore.ErrOrgMemberNotFound
		}
		s.logger.Error("failed to fetch instance admin by user id", "error", err)
		return nil, util.NewServiceError(http.StatusInternalServerError, err)
	}

	member := rowToOrganisationMember(row)
	return member, nil
}

// IsSoleOrganisationAdmin reads the scope and membership from one database snapshot.
// A disabled organisation still counts toward scope but cannot grant access.
func (s *Service) IsSoleOrganisationAdmin(ctx context.Context, userID string) (bool, error) {
	var allowed bool
	err := s.db.QueryRow(ctx, `WITH organisations AS (
    SELECT id, disabled_at
    FROM convoy.organisations
    WHERE deleted_at IS NULL
    LIMIT 2
)
SELECT EXISTS (
    SELECT 1
    FROM organisations org
    JOIN convoy.organisation_members member ON member.organisation_id = org.id
    WHERE (SELECT count(*) FROM organisations) = 1
        AND org.disabled_at IS NULL
        AND member.user_id = $1
        AND member.role_type = 'organisation_admin'
        AND member.deleted_at IS NULL
) AS is_admin;`, userID).Scan(&allowed)
	return allowed, err
}

// FetchAnyOrganisationAdminByUserID retrieves any organisation admin by user ID
func (s *Service) FetchAnyOrganisationAdminByUserID(ctx context.Context, userID string) (*datastore.OrganisationMember, error) {
	row, err := s.repo.FetchAnyOrganisationAdminByUserID(ctx, common.StringToPgText(userID))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, datastore.ErrOrgMemberNotFound
		}
		s.logger.Error("failed to fetch organisation admin by user id", "error", err)
		return nil, util.NewServiceError(http.StatusInternalServerError, err)
	}

	member := rowToOrganisationMember(row)
	return member, nil
}

// CountOrganisationMembers counts the number of active (non-deleted) members in an organisation
func (s *Service) CountOrganisationMembers(ctx context.Context, organisationID string) (int64, error) {
	count, err := s.repo.CountOrganisationMembers(ctx, common.StringToPgText(organisationID))
	if err != nil {
		s.logger.Error("failed to count organisation members", "error", err)
		return 0, util.NewServiceError(http.StatusInternalServerError, err)
	}

	return count.Int64, nil
}

// CountInstanceAdminUsers counts the number of instance admin users
func (s *Service) CountInstanceAdminUsers(ctx context.Context) (int64, error) {
	count, err := s.repo.CountInstanceAdminUsers(ctx)
	if err != nil {
		s.logger.Error("failed to count instance admin users", "error", err)
		return 0, util.NewServiceError(http.StatusInternalServerError, err)
	}

	return count.Int64, nil
}

// CountOrganisationAdminUsers counts the number of organisation admin users
func (s *Service) CountOrganisationAdminUsers(ctx context.Context) (int64, error) {
	count, err := s.repo.CountOrganisationAdminUsers(ctx)
	if err != nil {
		s.logger.Error("failed to count organisation admin users", "error", err)
		return 0, util.NewServiceError(http.StatusInternalServerError, err)
	}

	return count.Int64, nil
}

// HasInstanceAdminAccess checks if a user has instance admin access
func (s *Service) HasInstanceAdminAccess(ctx context.Context, userID string) (bool, error) {
	result, err := s.repo.HasInstanceAdminAccess(ctx, common.StringToPgText(userID))
	if err != nil {
		s.logger.Error("failed to check instance admin access", "error", err)
		return false, util.NewServiceError(http.StatusInternalServerError, err)
	}

	return result.Bool, nil
}

// IsFirstInstanceAdmin checks if a user is the first instance admin
func (s *Service) IsFirstInstanceAdmin(ctx context.Context, userID string) (bool, error) {
	isFirst, err := s.repo.IsFirstInstanceAdmin(ctx, common.StringToPgText(userID))
	if err != nil {
		s.logger.Error("failed to check if user is first instance admin", "error", err)
		return false, util.NewServiceError(http.StatusInternalServerError, err)
	}

	return isFirst, nil
}

// LoadOrganisationMembersPaged retrieves organisation members with pagination
func (s *Service) LoadOrganisationMembersPaged(ctx context.Context, organisationID, userID string, pageable datastore.Pageable) ([]*datastore.OrganisationMember, datastore.PaginationData, error) {
	// Determine direction for query
	direction := "next"
	if pageable.Direction == datastore.Prev {
		direction = "prev"
	}

	// Query organisation members with pagination
	rows, err := s.repo.FetchOrganisationMembersPaginated(ctx, repo.FetchOrganisationMembersPaginatedParams{
		Direction:      common.StringToPgText(direction),
		OrganisationID: common.StringToPgText(organisationID),
		UserID:         common.StringToPgText(userID),
		Cursor:         common.StringToPgText(pageable.Cursor()),
		LimitVal:       pgtype.Int8{Int64: int64(pageable.Limit()), Valid: true},
	})
	if err != nil {
		s.logger.Error("failed to load organisation members paged", "error", err)
		return nil, datastore.PaginationData{}, util.NewServiceError(http.StatusInternalServerError, err)
	}

	// Convert rows to organisation members
	members := make([]*datastore.OrganisationMember, 0, len(rows))
	for _, row := range rows {
		member := rowToOrganisationMember(row)
		members = append(members, member)
	}

	// Build IDs for pagination
	ids := make([]string, len(members))
	for i := range members {
		ids[i] = members[i].UID
	}

	// If we got more results than requested, trim the extra one (used for hasNext detection)
	if len(members) > pageable.PerPage {
		members = members[:len(members)-1]
	}

	// Count previous rows for pagination
	var prevRowCount datastore.PrevRowCount
	if len(members) > 0 {
		first := members[0]
		count, err2 := s.repo.CountPrevOrganisationMembers(ctx, repo.CountPrevOrganisationMembersParams{
			OrganisationID: common.StringToPgText(organisationID),
			Cursor:         common.StringToPgText(first.UID),
		})
		if err2 != nil {
			s.logger.Error("failed to count prev organisation members", "error", err2)
			return nil, datastore.PaginationData{}, util.NewServiceError(http.StatusInternalServerError, err2)
		}
		prevRowCount.Count = int(count.Int64)
	}

	// Build pagination data
	pagination := &datastore.PaginationData{PrevRowCount: prevRowCount}
	pagination = pagination.Build(pageable, ids)

	return members, *pagination, nil
}

// LoadUserOrganisationsPaged retrieves organisations for a user with pagination
func (s *Service) LoadUserOrganisationsPaged(ctx context.Context, userID string, pageable datastore.Pageable) ([]datastore.Organisation, datastore.PaginationData, error) {
	// Determine direction for query
	direction := "next"
	if pageable.Direction == datastore.Prev {
		direction = "prev"
	}

	// Query user organisations with pagination
	rows, err := s.repo.FetchUserOrganisationsPaginated(ctx, repo.FetchUserOrganisationsPaginatedParams{
		Direction: common.StringToPgText(direction),
		UserID:    common.StringToPgText(userID),
		Search:    common.StringToPgText(pageable.Search),
		Cursor:    common.StringToPgText(pageable.Cursor()),
		LimitVal:  pgtype.Int8{Int64: int64(pageable.Limit()), Valid: true},
	})
	if err != nil {
		s.logger.Error("failed to load user organisations paged", "error", err)
		return nil, datastore.PaginationData{}, util.NewServiceError(http.StatusInternalServerError, err)
	}

	// Convert rows to organisations
	organisations := make([]datastore.Organisation, 0, len(rows))
	for _, row := range rows {
		org := rowToOrganisation(row)
		organisations = append(organisations, org)
	}

	// Build IDs for pagination
	ids := make([]string, len(organisations))
	for i := range organisations {
		ids[i] = organisations[i].UID
	}

	// If we got more results than requested, trim the extra one (used for hasNext detection)
	if len(organisations) > pageable.PerPage {
		organisations = organisations[:len(organisations)-1]
	}

	// Count previous rows for pagination
	var prevRowCount datastore.PrevRowCount
	if len(organisations) > 0 {
		first := organisations[0]
		count, err2 := s.repo.CountPrevUserOrganisations(ctx, repo.CountPrevUserOrganisationsParams{
			UserID: common.StringToPgText(userID),
			Search: common.StringToPgText(pageable.Search),
			Cursor: common.StringToPgText(first.UID),
		})
		if err2 != nil {
			s.logger.Error("failed to count prev user organisations", "error", err2)
			return nil, datastore.PaginationData{}, util.NewServiceError(http.StatusInternalServerError, err2)
		}
		prevRowCount.Count = int(count.Int64)
	}

	// Build pagination data
	pagination := &datastore.PaginationData{PrevRowCount: prevRowCount}
	pagination = pagination.Build(pageable, ids)

	return organisations, *pagination, nil
}

// CountUserOrganisations returns the total number of organisations a user belongs to,
// honouring the same optional name/id search filter used by LoadUserOrganisationsPaged.
func (s *Service) CountUserOrganisations(ctx context.Context, userID, search string) (int64, error) {
	count, err := s.repo.CountUserOrganisations(ctx, repo.CountUserOrganisationsParams{
		UserID: common.StringToPgText(userID),
		Search: common.StringToPgText(search),
	})
	if err != nil {
		s.logger.Error("failed to count user organisations", "error", err)
		return 0, util.NewServiceError(http.StatusInternalServerError, err)
	}

	return count.Int64, nil
}

// FindUserProjects retrieves all projects for a user
func (s *Service) FindUserProjects(ctx context.Context, userID string) ([]datastore.Project, error) {
	rows, err := s.repo.FindUserProjects(ctx, common.StringToPgText(userID))
	if err != nil {
		s.logger.Error("failed to find user projects", "error", err)
		return nil, util.NewServiceError(http.StatusInternalServerError, err)
	}

	projects := make([]datastore.Project, 0, len(rows))
	for _, row := range rows {
		project := datastore.Project{
			UID:             row.ID,
			Name:            row.Name,
			Type:            datastore.ProjectType(row.Type),
			RetainedEvents:  int(row.RetainedEvents.Int32),
			LogoURL:         row.LogoUrl.String,
			OrganisationID:  row.OrganisationID,
			ProjectConfigID: row.ProjectConfigurationID,
			CreatedAt:       row.CreatedAt.Time,
			UpdatedAt:       row.UpdatedAt.Time,
		}
		projects = append(projects, project)
	}

	return projects, nil
}
