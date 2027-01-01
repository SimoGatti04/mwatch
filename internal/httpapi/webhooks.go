package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// handleSeerrWebhook acts as a pre-download gatekeeper for Seerr MEDIA_PENDING requests.
// If the requested movie/season is already available on the common streaming intersection,
// it declines the request in Seerr and logs the event; otherwise it auto-approves it.
func (s *Server) handleSeerrWebhook(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		NotificationType string `json:"notification_type"`
		Event            string `json:"event"`
		Subject          string `json:"subject"`
		Media            struct {
			MediaType string `json:"media_type"`
			TmdbID    string `json:"tmdbId"`
		} `json:"media"`
		Request struct {
			RequestID string `json:"request_id"`
		} `json:"request"`
		Extra []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"extra"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}
	nt := strings.ToUpper(strings.TrimSpace(payload.NotificationType))
	if nt != "MEDIA_PENDING" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "type": nt})
		return
	}

	tmdbID, _ := strconv.ParseInt(strings.TrimSpace(payload.Media.TmdbID), 10, 64)
	requestID, _ := strconv.ParseInt(strings.TrimSpace(payload.Request.RequestID), 10, 64)
	mediaType := "movie"
	if strings.EqualFold(payload.Media.MediaType, "tv") {
		mediaType = "series"
	}
	if tmdbID <= 0 || requestID <= 0 {
		writeJSON(w, http.StatusOK, map[string]string{"status": "missing_ids"})
		return
	}

	// Parse requested season if present (single season requests).
	seasonNum := 0
	for _, ex := range payload.Extra {
		if strings.EqualFold(ex.Name, "Requested Seasons") {
			parts := strings.Split(ex.Value, ",")
			if len(parts) == 1 {
				if n, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil && n > 0 {
					seasonNum = n
				}
			}
		}
	}

	check, err := s.streaming.CheckPreDownload(r.Context(), mediaType, 0, seasonNum, tmdbID, payload.Subject)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}

	if check.Blocked {
		if err := s.seerr.DeclineRequest(r.Context(), requestID); err != nil {
			s.streaming.LogSeerrDecision(r.Context(), mediaType, tmdbID, payload.Subject, check.MatchedProviders, true, "Errore decline Seerr: "+err.Error())
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		s.streaming.LogSeerrDecision(r.Context(), mediaType, tmdbID, payload.Subject, check.MatchedProviders, true,
			fmt.Sprintf("Richiesta rifiutata: disponibile su %v", check.MatchedProviders))
		writeJSON(w, http.StatusOK, map[string]any{"decision": "declined", "providers": check.MatchedProviders})
		return
	}

	if err := s.seerr.ApproveRequest(r.Context(), requestID); err != nil {
		s.streaming.LogSeerrDecision(r.Context(), mediaType, tmdbID, payload.Subject, check.MatchedProviders, false, "Errore approve Seerr: "+err.Error())
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	msg := "Richiesta approvata (non presente in intersezione)"
	if check.Reason == "dry_run" {
		msg = fmt.Sprintf("Richiesta approvata (dry_run, disponibile su %v)", check.MatchedProviders)
	} else if check.Reason == "excluded" {
		msg = "Richiesta approvata (titolo escluso)"
	}
	s.streaming.LogSeerrDecision(r.Context(), mediaType, tmdbID, payload.Subject, check.MatchedProviders, false, msg)
	writeJSON(w, http.StatusOK, map[string]any{"decision": "approved", "reason": check.Reason})
}

// handleArrWebhook handles Radarr/Sonarr MovieAdded, SeriesAdd, and Grab webhooks.
// If the added title is already on the common streaming intersection, it unmonitors it
// and marks managed_by_sync=1 so it will be re-added when it leaves streaming.
func (s *Server) handleArrWebhook(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		EventType string `json:"eventType"`
		Movie     *struct {
			ID     int64  `json:"id"`
			TmdbID int64  `json:"tmdbId"`
			Title  string `json:"title"`
		} `json:"movie"`
		Series *struct {
			ID     int64  `json:"id"`
			TmdbID int64  `json:"tmdbId"`
			Title  string `json:"title"`
		} `json:"series"`
		Episodes []struct {
			SeasonNumber int `json:"seasonNumber"`
		} `json:"episodes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return
	}

	ev := strings.TrimSpace(payload.EventType)
	if ev != "MovieAdded" && ev != "SeriesAdd" && ev != "Grab" {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ignored", "eventType": ev})
		return
	}

	mediaType := ""
	var arrID, tmdbID int64
	title := ""
	seasonNum := 0
	if payload.Movie != nil && payload.Movie.TmdbID > 0 {
		mediaType = "movie"
		arrID = payload.Movie.ID
		tmdbID = payload.Movie.TmdbID
		title = payload.Movie.Title
	} else if payload.Series != nil && payload.Series.TmdbID > 0 {
		mediaType = "series"
		arrID = payload.Series.ID
		tmdbID = payload.Series.TmdbID
		title = payload.Series.Title
		if len(payload.Episodes) > 0 && payload.Episodes[0].SeasonNumber > 0 {
			seasonNum = payload.Episodes[0].SeasonNumber
		}
	} else {
		writeJSON(w, http.StatusOK, map[string]string{"status": "missing_media"})
		return
	}

	check, err := s.streaming.CheckPreDownload(r.Context(), mediaType, arrID, seasonNum, tmdbID, title)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	if !check.Blocked {
		writeJSON(w, http.StatusOK, map[string]any{"status": "allowed", "reason": check.Reason})
		return
	}
	if err := s.streaming.RecordArrBlocked(r.Context(), mediaType, arrID, seasonNum, tmdbID, title, check.MatchedProviders); err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "blocked", "providers": check.MatchedProviders})
}
