package api

import (
	"net/http"
	"sort"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/client"
)

// networkOutgoing are the hosts a box may reach (grants of its http SDK).
type networkOutgoing struct {
	Box     string         `json:"box"`
	Project string         `json:"project,omitempty"`
	State   tsbox.BoxState `json:"state"`
	Hosts   []string       `json:"hosts"`
}

type networkView struct {
	Gateway  string             `json:"gateway,omitempty"` // address of the gateway; "" if off
	Routes   []client.RouteInfo `json:"routes"`            // exposed boxes at /<box>/
	Outgoing []networkOutgoing  `json:"outgoing"`
}

// network shows what connects the boxes of an environment with the outside: the gateway and the exposed boxes
// (incoming, GET /v1/routes of tsboxd 0.7.0+) and allowed hosts (outgoing). The boxes themselves have no network.
func (s *Server) network(w http.ResponseWriter, r *http.Request) {
	e, c, ok := s.client(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	routes, err := c.Routes(ctx)
	if err != nil {
		daemonErr(w, e, err)
		return
	}
	boxes, err := c.List(ctx, true)
	if err != nil {
		daemonErr(w, e, err)
		return
	}
	v := networkView{Gateway: routes.Gateway, Routes: routes.Routes, Outgoing: []networkOutgoing{}}
	if v.Routes == nil {
		v.Routes = []client.RouteInfo{}
	}
	for _, b := range boxes {
		for _, sdk := range b.SDKs {
			if sdk.Name == "http" && len(sdk.Grants["host"]) > 0 {
				v.Outgoing = append(v.Outgoing, networkOutgoing{Box: b.Name, Project: b.Labels[client.LabelProject],
					State: b.State, Hosts: sdk.Grants["host"]})
			}
		}
	}
	sort.Slice(v.Outgoing, func(i, j int) bool { return v.Outgoing[i].Box < v.Outgoing[j].Box })
	writeJSON(w, http.StatusOK, v)
}
