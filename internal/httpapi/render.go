package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
)

// maxBodyBytes bounds request bodies so a malformed client cannot exhaust memory.
const maxBodyBytes = 1 << 20

// errorBody is the single error envelope used by every endpoint.
type errorBody struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	RequestID string            `json:"request_id"`
	Details   map[string]string `json:"details,omitempty"`
}

// writeJSON renders a successful payload.
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if payload == nil {
		return
	}
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(payload)
}

// marshalJSON renders a payload for the idempotency store and the response.
func marshalJSON(payload any) ([]byte, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInternal, "response payload is not serialisable", err)
	}
	return encoded, nil
}

// writeRaw renders a previously stored response body.
func writeRaw(w http.ResponseWriter, status int, body []byte) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// writeError renders the shared error envelope with a stable code.
func (s *Server) writeError(w http.ResponseWriter, r *http.Request, err error) {
	classified := apperr.Classify(err)
	status := apperr.HTTPStatus(classified.Code())
	requestID := reqctx.RequestID(r.Context())

	if status >= http.StatusInternalServerError {
		s.logger.Error(r.Context(), "request failed", map[string]string{
			"path":   r.URL.Path,
			"method": r.Method,
			"error":  err.Error(),
		})
	} else {
		s.logger.Debug(r.Context(), "request rejected", map[string]string{
			"path":   r.URL.Path,
			"method": r.Method,
			"code":   string(classified.Code()),
		})
	}

	writeJSON(w, status, errorBody{Error: errorPayload{
		Code:      string(classified.Code()),
		Message:   classified.Message(),
		RequestID: requestID,
		Details:   classified.Details(),
	}})
}

// decodeJSON reads and validates a JSON request body.
func decodeJSON(r *http.Request, target any) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidArgument, "request body could not be read", err)
	}
	if len(body) > maxBodyBytes {
		return nil, apperr.New(apperr.CodeInvalidArgument, "request body is too large")
	}
	if len(body) == 0 {
		return nil, apperr.New(apperr.CodeInvalidArgument, "request body must not be empty")
	}
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidArgument, "request body is not valid JSON for this endpoint", err)
	}
	if decoder.More() {
		return nil, apperr.New(apperr.CodeInvalidArgument, "request body must contain exactly one JSON document")
	}
	return body, nil
}

// pathID reads a positive identifier from a path segment.
func pathID(r *http.Request, name string) (int64, error) {
	raw := r.PathValue(name)
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value <= 0 {
		return 0, apperr.Newf(apperr.CodeInvalidArgument, "path parameter %s must be a positive integer", name)
	}
	return value, nil
}

// parseRequestQuery builds a list query from the URL parameters.
func parseRequestQuery(r *http.Request) (repository.RequestQuery, error) {
	values := r.URL.Query()
	query := repository.RequestQuery{}

	if raw := strings.TrimSpace(values.Get("page")); raw != "" {
		page, err := strconv.Atoi(raw)
		if err != nil {
			return repository.RequestQuery{}, apperr.New(apperr.CodeInvalidArgument, "page must be an integer")
		}
		if page < 1 {
			return repository.RequestQuery{}, apperr.New(apperr.CodeInvalidArgument, "page must be at least 1")
		}
		query.Page.Number = page
	}
	if raw := strings.TrimSpace(values.Get("page_size")); raw != "" {
		size, err := strconv.Atoi(raw)
		if err != nil {
			return repository.RequestQuery{}, apperr.New(apperr.CodeInvalidArgument, "page_size must be an integer")
		}
		if size < 1 {
			return repository.RequestQuery{}, apperr.New(apperr.CodeInvalidArgument, "page_size must be at least 1")
		}
		query.Page.Size = size
	}
	if raw := strings.TrimSpace(values.Get("client_id")); raw != "" {
		clientID, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return repository.RequestQuery{}, apperr.New(apperr.CodeInvalidArgument, "client_id must be an integer")
		}
		query.Filter.ClientID = clientID
	}
	if raw := strings.TrimSpace(values.Get("category")); raw != "" {
		query.Filter.Category = raw
	}
	if raw := strings.TrimSpace(values.Get("status")); raw != "" {
		for _, candidate := range strings.Split(raw, ",") {
			status, err := assay.ParseRequestStatus(candidate)
			if err != nil {
				return repository.RequestQuery{}, err
			}
			query.Filter.Statuses = append(query.Filter.Statuses, status)
		}
	}
	if raw := strings.TrimSpace(values.Get("sort")); raw != "" {
		query.Sort.Field = raw
	}
	if raw := strings.TrimSpace(values.Get("order")); raw != "" {
		query.Sort.Direction = repository.SortDirection(strings.ToLower(raw))
	}
	return query, nil
}
