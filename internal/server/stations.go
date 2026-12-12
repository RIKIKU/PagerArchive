package server

import (
	"context"
)

// MetaStations tells the browser about the network profile's stations
// (R35j): how many, and their credit for the map's credits. Never their
// names: a page shown at one carries its own.
type MetaStations struct {
	Count       int    `json:"count"`
	Attribution string `json:"attribution,omitempty"`
}

func (s *Server) metaStations() *MetaStations {
	if s.Stations == nil {
		return nil
	}
	return &MetaStations{Count: s.Stations.Count, Attribution: s.Stations.Attribution}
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
