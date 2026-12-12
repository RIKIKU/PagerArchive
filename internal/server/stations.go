package server

import (
	"context"
	"net/http"
)

// MetaStations tells the browser about the network profile's stations
// (R35j, R35k): how many, their credit for the map's credits, and the
// version of the map's Stations layer (GET /api/v1/map/stations?v=…).
type MetaStations struct {
	Count       int    `json:"count"`
	Attribution string `json:"attribution,omitempty"`
	Version     string `json:"version"`
}

func (s *Server) metaStations() *MetaStations {
	if s.Stations == nil {
		return nil
	}
	return &MetaStations{Count: s.Stations.Count, Attribution: s.Stations.Attribution, Version: s.Stations.Version}
}

// mapStations serves every station for the map's Stations layer (R35k), as
// GeoJSON points with their names, kept and checked as an areas layer's
// outlines are (serveMapData). Without stations, there's no such layer.
func (s *Server) mapStations(w http.ResponseWriter, r *http.Request) {
	if s.Stations == nil {
		problem(w, http.StatusNotFound, "the network profile names no stations")
		return
	}
	serveMapData(w, r, s.Stations.Version, s.Stations.Map, s.Stations.MapGzip)
}

// stationAliases is the aliases whose names name a station (R35j, ADR 0061),
// matched now, from their names as they are: a renamed alias, or a changed
// stations file, needs nothing worked out again. None without stations.
func (s *Server) stationAliases(ctx context.Context) ([]int64, error) {
	if s.Stations == nil {
		return nil, nil
	}
	aliases, err := s.Store.AllAliases(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, a := range aliases {
		if _, ok := s.Stations.Match(a.Name); ok {
			ids = append(ids, a.ID)
		}
	}
	return ids, nil
}
