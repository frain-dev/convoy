package handlers

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/render"

	"github.com/frain-dev/convoy/api/models"
	"github.com/frain-dev/convoy/datastore"
	"github.com/frain-dev/convoy/internal/meta_events"
	"github.com/frain-dev/convoy/services"
	"github.com/frain-dev/convoy/util"
)

// GetMetaEventsPaged
//
//	@Summary		List all meta events
//	@Description	This endpoint fetches meta events with pagination
//	@Id				GetMetaEventsPaged
//	@Tags			Meta Events
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string						true	"Project ID"
//	@Param			request		query		models.QueryListMetaEvent	false	"Query Params"
//	@Success		200			{object}	util.ServerResponse{data=models.PagedResponse{content=[]models.MetaEventResponse}}
//	@Failure		400,401,404	{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/meta-events [get]
func (h *Handler) GetMetaEventsPaged(w http.ResponseWriter, r *http.Request) {
	if h.rejectPortalLinkToken(w, r) {
		return
	}

	var q *models.QueryListMetaEvent
	data, err := q.Transform(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusBadRequest))
		return
	}

	project, err := h.retrieveProject(r)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	metaEvents, paginationData, err := meta_events.New(h.A.Logger, h.A.DB).LoadMetaEventsPaged(r.Context(), project.UID, data.Filter)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse("an error occurred while fetching meta events", http.StatusInternalServerError))
		return
	}

	resp := models.NewListResponse(metaEvents, func(metaEvent datastore.MetaEvent) models.MetaEventResponse {
		return models.MetaEventResponse{MetaEvent: &metaEvent}
	})
	_ = render.Render(w, r, util.NewServerResponse("Meta events fetched successfully",
		models.PagedResponse{Content: resp, Pagination: &paginationData}, http.StatusOK))
}

// GetMetaEvent
//
//	@Summary		Retrieve a meta event
//	@Description	This endpoint retrieves a meta event
//	@Id				GetMetaEvent
//	@Tags			Meta Events
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string	true	"Project ID"
//	@Param			metaEventID	path		string	true	"meta event id"
//	@Success		200			{object}	util.ServerResponse{data=models.MetaEventResponse}
//	@Failure		400,401,404	{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/meta-events/{metaEventID} [get]
func (h *Handler) GetMetaEvent(w http.ResponseWriter, r *http.Request) {
	if h.rejectPortalLinkToken(w, r) {
		return
	}

	metaEvent, err := h.retrieveMetaEvent(r)
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusNotFound))
		return
	}

	resp := &models.MetaEventResponse{MetaEvent: metaEvent}
	_ = render.Render(w, r, util.NewServerResponse("Meta event fetched successfully",
		resp, http.StatusOK))
}

// ResendMetaEvent
//
//	@Summary		Retry meta event
//	@Description	This endpoint retries a meta event
//	@Tags			Meta Events
//	@Id				ResendMetaEvent
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string	true	"Project ID"
//	@Param			metaEventID	path		string	true	"meta event id"
//	@Success		200			{object}	util.ServerResponse{data=models.MetaEventResponse}
//	@Failure		400,401,404	{object}	util.ServerResponse{data=Stub}
//	@Security		ApiKeyAuth
//	@Router			/v1/projects/{projectID}/meta-events/{metaEventID}/resend [put]
func (h *Handler) ResendMetaEvent(w http.ResponseWriter, r *http.Request) {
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
	metaEventRepo := meta_events.New(h.A.Logger, h.A.DB)
	metaEvent, err := metaEventRepo.FindMetaEventByID(r.Context(), project.UID, chi.URLParam(r, "metaEventID"))
	if err != nil {
		_ = render.Render(w, r, util.NewErrorResponse(err.Error(), http.StatusNotFound))
		return
	}

	metaEventService := &services.MetaEventService{Queue: h.A.Queue, MetaEventRepo: metaEventRepo, Logger: h.A.Logger}
	err = metaEventService.Run(r.Context(), metaEvent)
	if err != nil {
		_ = render.Render(w, r, util.NewServiceErrResponse(err))
		return
	}

	resp := &models.MetaEventResponse{MetaEvent: metaEvent}
	_ = render.Render(w, r, util.NewServerResponse("Meta event processed for retry successfully", resp, http.StatusOK))
}

func (h *Handler) retrieveMetaEvent(r *http.Request) (*datastore.MetaEvent, error) {
	project, err := h.retrieveProject(r)
	if err != nil {
		return &datastore.MetaEvent{}, err
	}

	metaEventID := chi.URLParam(r, "metaEventID")
	metaEventRepo := meta_events.New(h.A.Logger, h.A.DB)
	return metaEventRepo.FindMetaEventByID(r.Context(), project.UID, metaEventID)
}
