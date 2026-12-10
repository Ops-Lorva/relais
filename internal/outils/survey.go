package outils

import (
	"context"
	"errors"
	"net/netip"
	"sync"

	"github.com/Ops-Lorva/relais/internal/agentproto"
	"github.com/Ops-Lorva/relais/internal/app"
)

// Refusals of a scheduled survey (LaunchSurvey).
var (
	ErrSurveyOffline     = errors.New("outils: survey: box offline")
	ErrSurveyUnavailable = errors.New("outils: survey: box cannot scan")
	ErrSurveyBusy        = errors.New("outils: survey: box busy")
	ErrSurveyTarget      = errors.New("outils: survey: invalid target")
)

// hubs holds the tools hub mounted by Register for each Deps, for the
// launches that do not come from a page.
var hubs sync.Map // *app.Deps → *hub

// systemActor is the name the journal shows for the schedule's launches.
const systemActor = "système"

// CanSurvey says whether box boitierID can run a survey: any full box; a
// lite box only while it announces the scan (nmap installed).
func CanSurvey(d *app.Deps, boitierID int64) bool {
	if d.Agents == nil {
		return false
	}
	return !d.Agents.Lite(boitierID) || app.HasCapability(d.Agents.Capabilities(boitierID), agentproto.ToolCapability(agentproto.OutilScan))
}

// LaunchSurvey launches, on behalf of the schedule, what "Survey from
// <box>" launches: the discovery scan of subnet target (IPv4, a /22 at
// most) by box boitierID. No user: the execution has no lance_par and the
// journal names the system (tools.audit.scheduled). Returns the
// execution's id.
func LaunchSurvey(ctx context.Context, d *app.Deps, boitierID int64, target string) (string, error) {
	p, err := netip.ParsePrefix(target)
	if err != nil || !p.Addr().Is4() || p.Bits() < prefixeScanMin {
		return "", ErrSurveyTarget
	}
	v, ok := hubs.Load(d)
	if !ok {
		return "", ErrSurveyUnavailable
	}
	h := v.(*hub)
	if !d.Agents.EnLigne(boitierID) {
		return "", ErrSurveyOffline
	}
	var version string
	if err := d.DB.QueryRowContext(ctx, `SELECT IFNULL(version_agent, '') FROM boitiers WHERE id = ? AND revoque_le IS NULL`, boitierID).Scan(&version); err != nil {
		return "", err
	}
	if agentproto.AgentTropAncien(version) || !CanSurvey(d, boitierID) {
		return "", ErrSurveyUnavailable
	}
	params := map[string]string{"profil": "decouverte", "cible": p.Masked().String()}
	id, cle, err := h.demarrer(ctx, boitierID, agentproto.OutilScan, params, nil, systemActor, "tools.audit.scheduled")
	if err != nil {
		return "", err
	}
	if cle != "" {
		return "", ErrSurveyBusy
	}
	return id, nil
}
