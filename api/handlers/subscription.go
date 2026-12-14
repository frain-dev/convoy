package handlers

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"

	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/internal/endpoints"
	"github.com/frain-dev/convoy/internal/organisations"
	"github.com/frain-dev/convoy/internal/pkg/middleware"
	"github.com/frain-dev/convoy/internal/sources"
	"github.com/frain-dev/convoy/pkg/transform"
	"github.com/frain-dev/convoy/services"
	"github.com/frain-dev/convoy/util"
)

// GetSubscriptions
//
//	@Summary		List all subscriptions
//	@Description	List subscriptions. A row includes has_event_type_filters when a per-event-type filter has body, header, query, or path rules.
//	@Id				GetSubscriptions
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string							true	"Project ID"
//	@Param			request		query		models.QueryListSubscription	false	"Query Params"
//	@Success		200			{object}	util.ServerResponse{data=models.PagedResponse{content=[]models.SubscriptionResponse}}
//	@Failure		400,401,404	{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions [get]
func (h *Handler) GetSubscriptions(w http.ResponseWriter, r *http.Request) {
	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	var q *models.QueryListSubscription
	data := q.Transform(r)

	authUser := middleware.GetAuthUserFromContext(r.Context())

	if h.IsReqWithPortalLinkToken(authUser) {
		portalLink, err := h.retrievePortalLinkFromToken(r)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		endpointIDs, err := h.getEndpoints(r, portalLink)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		if len(endpointIDs) == 0 {
			_ = render.Render(w, r, util.NewServerResponse("Subscriptions fetched successfully",
				models.PagedResponse{Content: []models.SubscriptionResponse{}, Pagination: &datastore.PaginationData{PerPage: 0}}, http.StatusOK))
			return
		}

		// verify that the listed endpoints are all in this portal link
		if len(data.FilterBy.EndpointIDs) != 0 {
			for _, endpointID := range data.FilterBy.EndpointIDs {
				if !util.StringSliceContains(endpointIDs, endpointID) {
					_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
					return
				}
			}
		} else {
			data.FilterBy.EndpointIDs = endpointIDs
		}
	}

	subsList, paginationData, err := h.subscriptionRepo().LoadSubscriptionsPaged(r.Context(), project.UID, data.FilterBy, data.Pageable)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "an error occurred while fetching subscriptions", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse("an error occurred while fetching subscriptions", http.StatusInternalServerError))
		return
	}

	if subsList == nil {
		subsList = make([]datastore.Subscription, 0)
	}

	var org *datastore.Organisation
	orgRepo := organisations.New(h.A.Logger, h.A.DB)
	org, err = orgRepo.FetchOrganisationByID(r.Context(), project.OrganisationID)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	var customDomain string
	if org == nil {
		customDomain = ""
	} else {
		customDomain = org.CustomDomain.ValueOrZero()
	}

	baseUrl, err := h.retrieveHost()
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	for i := range subsList {
		fillSourceURL(subsList[i].Source, baseUrl, customDomain)
		if subsList[i].FilterConfig != nil {
			subsList[i].FilterConfig.Filter.Headers = subsList[i].FilterConfig.Filter.RawHeaders
			subsList[i].FilterConfig.Filter.Body = subsList[i].FilterConfig.Filter.RawBody
		}
	}

	resp := models.NewListResponse(subsList, func(subscription datastore.Subscription) models.SubscriptionResponse {
		return models.SubscriptionResponse{Subscription: &subscription}
	})
	_ = render.Render(w, r, util.NewServerResponse("Subscriptions fetched successfully",
		models.PagedResponse{Content: &resp, Pagination: &paginationData}, http.StatusOK))
}

// GetSubscription
//
//	@Summary		Retrieve a subscription
//	@Description	This endpoint retrieves a single subscription
//	@Id				GetSubscription
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID		path		string	true	"Project ID"
//	@Param			subscriptionID	path		string	true	"subscription id"
//	@Success		200				{object}	util.ServerResponse{data=models.SubscriptionResponse}
//	@Failure		400,401,404		{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions/{subscriptionID} [get]
func (h *Handler) GetSubscription(w http.ResponseWriter, r *http.Request) {
	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	subscription, err := h.subscriptionRepo().FindSubscriptionByID(r.Context(), project.UID, chi.URLParam(r, "subscriptionID"))
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to find subscription", "error", err)
		if errors.Is(err, datastore.ErrSubscriptionNotFound) {
			_ = render.Render(w, r, util.NewErrorResponse("failed to find subscription", http.StatusNotFound))
			return
		}
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	authUser := middleware.GetAuthUserFromContext(r.Context())
	if !h.ensurePortalLinkOwnsEndpoints(w, r, authUser, subscription.EndpointID) {
		return
	}

	if subscription.FilterConfig != nil {
		subscription.FilterConfig.Filter.Headers = subscription.FilterConfig.Filter.RawHeaders
		subscription.FilterConfig.Filter.Body = subscription.FilterConfig.Filter.RawBody
	}

	resp := &models.SubscriptionResponse{Subscription: subscription}
	_ = render.Render(w, r, util.NewServerResponse("Subscription fetched successfully", resp, http.StatusOK))
}

// CreateSubscription
//
//	@Summary		Create a subscription
//	@Description	This endpoint creates a subscriptions
//	@Id				CreateSubscription
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID		path		string						true	"Project ID"
//	@Param			subscription	body		models.CreateSubscription	true	"Subscription details"
//	@Success		201				{object}	util.ServerResponse{data=models.SubscriptionResponse}
//	@Failure		400,401,404		{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions [post]
func (h *Handler) CreateSubscription(w http.ResponseWriter, r *http.Request) {
	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}
	if !h.requireJWTProjectManage(w, r, project) {
		return
	}

	var sub models.CreateSubscription
	err = util.ReadJSON(r, &sub)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	err = sub.Validate()
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	authUser := middleware.GetAuthUserFromContext(r.Context())

	if h.IsReqWithPortalLinkToken(authUser) {
		portalLink, err := h.retrievePortalLinkFromToken(r)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		endpointIDs, err := h.getEndpoints(r, portalLink)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		if !util.StringSliceContains(endpointIDs, sub.EndpointID) {
			_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
			return
		}
	}

	cs := services.NewCreateSubscriptionService(
		h.subscriptionRepo(),
		endpoints.New(h.A.Logger, h.A.DB),
		sources.New(h.A.Logger, h.A.DB),
		project,
		&sub,
		h.A.Licenser,
		h.A.Logger,
	)

	subscription, err := cs.Run(r.Context())
	if err != nil {
		h.A.Logger.Error("failed to create subscription", "error", err)
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	resp := models.SubscriptionResponse{Subscription: subscription}
	_ = render.Render(w, r, util.NewServerResponse("Subscription created successfully", resp, http.StatusCreated))
}

// DeleteSubscription
//
//	@Summary		Delete subscription
//	@Description	This endpoint deletes a subscription
//	@Id				DeleteSubscription
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID		path		string	true	"Project ID"
//	@Param			subscriptionID	path		string	true	"subscription id"
//	@Success		200				{object}	util.ServerResponse{data=Stub}
//	@Failure		400,401,404		{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions/{subscriptionID} [delete]
func (h *Handler) DeleteSubscription(w http.ResponseWriter, r *http.Request) {
	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}
	if !h.requireJWTProjectManage(w, r, project) {
		return
	}

	sub, err := h.subscriptionRepo().FindSubscriptionByID(r.Context(), project.UID, chi.URLParam(r, "subscriptionID"))
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to find subscription", "error", err)
		if errors.Is(err, datastore.ErrSubscriptionNotFound) {
			_ = render.Render(w, r, util.NewErrorResponse("failed to find subscription", http.StatusNotFound))
			return
		}
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	authUser := middleware.GetAuthUserFromContext(r.Context())
	if h.IsReqWithPortalLinkToken(authUser) {
		portalLink, err := h.retrievePortalLinkFromToken(r)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		endpointIDs, err := h.getEndpoints(r, portalLink)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		if !util.StringSliceContains(endpointIDs, sub.EndpointID) {
			_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
			return
		}
	}

	err = h.subscriptionRepo().DeleteSubscription(r.Context(), project.UID, sub)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to delete subscription", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse("failed to delete subscription", http.StatusBadRequest))
		return
	}

	_ = render.Render(w, r, util.NewServerResponse("Subscription deleted successfully", nil, http.StatusOK))
}

// UpdateSubscription
//
//	@Summary		Update a subscription
//	@Description	This endpoint updates a subscription
//	@Id				UpdateSubscription
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID		path		string						true	"Project ID"
//	@Param			subscriptionID	path		string						true	"subscription id"
//	@Param			subscription	body		models.UpdateSubscription	true	"Subscription Details"
//	@Success		202				{object}	util.ServerResponse{data=models.SubscriptionResponse}
//	@Failure		400,401,404		{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions/{subscriptionID} [put]
func (h *Handler) UpdateSubscription(w http.ResponseWriter, r *http.Request) {
	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}
	if !h.requireJWTProjectManage(w, r, project) {
		return
	}

	var update models.UpdateSubscription
	err = util.ReadJSON(r, &update)
	if err != nil {
		h.A.Logger.Error(err.Error(), "error", err)
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	err = update.Validate()
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	authUser := middleware.GetAuthUserFromContext(r.Context())

	if h.IsReqWithPortalLinkToken(authUser) {
		portalLink, err := h.retrievePortalLinkFromToken(r)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		endpointIDs, err := h.getEndpoints(r, portalLink)
		if err != nil {
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		sub, err := h.subscriptionRepo().FindSubscriptionByID(r.Context(), project.UID, chi.URLParam(r, "subscriptionID"))
		if err != nil {
			h.A.Logger.ErrorContext(r.Context(), "failed to find subscription", "error", err)
			if errors.Is(err, datastore.ErrSubscriptionNotFound) {
				_ = render.Render(w, r, util.NewErrorResponse("failed to find subscription", http.StatusNotFound))
				return
			}
			_ = render.Render(w, r, util.NewServiceErrResponse(err))
			return
		}

		if !util.StringSliceContains(endpointIDs, sub.EndpointID) {
			_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
			return
		}

		// A portal link may only retarget a subscription onto an endpoint it
		// owns. Without this, owning endpoint A is enough to move the
		// subscription to any endpoint B in the project. Failure policy: fail
		// closed 401 when the requested endpoint is not owned.
		if !util.IsStringEmpty(update.EndpointID) && !util.StringSliceContains(endpointIDs, update.EndpointID) {
			_ = render.Render(w, r, util.NewErrorResponse("unauthorized", http.StatusUnauthorized))
			return
		}
	}

	us := services.NewUpdateSubscriptionService(
		h.subscriptionRepo(),
		endpoints.New(h.A.Logger, h.A.DB),
		h.projectRepo(),
		sources.New(h.A.Logger, h.A.DB),
		h.A.Licenser,
		h.A.Logger,
		project.UID,
		chi.URLParam(r, "subscriptionID"),
		&update,
	)

	sub, err := us.Run(r.Context())
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	resp := models.SubscriptionResponse{Subscription: sub}
	_ = render.Render(w, r, util.NewServerResponse("Subscription updated successfully", resp, http.StatusAccepted))
}

// ToggleSubscriptionStatus
//
//	@Summary		Toggle subscription status
//	@Description	This endpoint toggles a subscription status. Retained for backward compatibility.
//	@Id				ToggleSubscriptionStatus
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID		path		string	true	"Project ID"
//	@Param			subscriptionID	path		string	true	"subscription id"
//	@Success		202				{object}	util.ServerResponse{data=Stub}
//	@Failure		400,401,404		{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions/{subscriptionID}/toggle_status [put]
func (h *Handler) ToggleSubscriptionStatus(w http.ResponseWriter, r *http.Request) {
	// For backward compatibility. Return an empty object (not null) so the
	// documented Stub response schema matches what generated clients parse.
	_ = render.Render(w, r, util.NewServerResponse("Subscription status updated successfully", Stub{}, http.StatusAccepted))
}

// TestSubscriptionFilter
//
//	@Summary		Validate subscription filter
//	@Description	This endpoint validates that a filter will match a certain payload structure.
//	@Id				TestSubscriptionFilter
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string				true	"Project ID"
//	@Param			filter		body		models.TestFilter	true	"Filter Details"
//	@Success		200			{object}	util.ServerResponse{data=boolean}
//	@Failure		400,401,404	{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions/test_filter [post]
func (h *Handler) TestSubscriptionFilter(w http.ResponseWriter, r *http.Request) {
	if !h.A.Licenser.AdvancedSubscriptions() {
		_ = render.Render(w, r, util.NewErrorResponse("your instance does not have access to subscription filters, upgrade to access this feature", http.StatusBadRequest))
		return
	}

	var test models.TestFilter
	err := util.ReadJSON(r, &test)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	subRepo := h.subscriptionRepo()
	isBodyValid, err := subRepo.TestSubscriptionFilter(r.Context(), test.Request.Body, test.Schema.Body, false)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to validate subscription filter", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse("failed to validate subscription filter", http.StatusBadRequest))
		return
	}

	isHeaderValid, err := subRepo.TestSubscriptionFilter(r.Context(), test.Request.Headers, test.Schema.Headers, false)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to validate subscription filter", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse("failed to validate subscription filter", http.StatusBadRequest))
		return
	}

	isQueryValid, err := subRepo.TestSubscriptionFilter(r.Context(), test.Request.Query, test.Schema.Query, false)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to validate subscription filter", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse("failed to validate subscription filter", http.StatusBadRequest))
		return
	}

	isPathValid, err := subRepo.TestSubscriptionFilter(r.Context(), test.Request.Path, test.Schema.Path, false)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to validate subscription filter", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse("failed to validate subscription filter", http.StatusBadRequest))
		return
	}

	isValid := isBodyValid && isHeaderValid && isQueryValid && isPathValid

	_ = render.Render(w, r, util.NewServerResponse("Filter validated successfully", isValid, http.StatusOK))
}

// TestSubscriptionFunction
//
//	@Summary		Test a subscription function
//	@Description	This endpoint test runs a transform function against a payload.
//	@Id				TestSubscriptionFunction
//	@Tags			Subscriptions
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string					true	"Project ID"
//	@Param			filter		body		models.FunctionRequest	true	"Function Details"
//	@Success		200			{object}	util.ServerResponse{data=models.FunctionResponse}
//	@Failure		400,401,404	{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/subscriptions/test_function [post]
func (h *Handler) TestSubscriptionFunction(w http.ResponseWriter, r *http.Request) {
	if h.rejectPortalLinkToken(w, r) {
		return
	}
	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}
	if !h.requireJWTProjectManage(w, r, project) {
		return
	}

	if !h.A.Licenser.Transformations() {
		_ = render.Render(w, r, util.NewErrorResponse("your instance does not have access to transformations, upgrade to access this feature", http.StatusBadRequest))
		return
	}

	var test models.FunctionRequest
	err = util.ReadJSON(r, &test)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	transformer := transform.NewTransformer()
	mutatedPayload, consoleLog, err := transformer.Transform(test.Function, test.Payload)
	if err != nil {
		h.A.Logger.ErrorContext(r.Context(), "failed to transform function", "error", err)
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	functionResponse := models.FunctionResponse{
		Payload: mutatedPayload,
		Log:     consoleLog,
	}

	_ = render.Render(w, r, util.NewServerResponse("Transformer function run successfully", functionResponse, http.StatusOK))
}
