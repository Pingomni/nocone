package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/Pingomni/nocone/internal/auth"
	"github.com/Pingomni/nocone/internal/ipam"
	"github.com/Pingomni/nocone/internal/poller"
)

func (s *Server) ipamRoutes(r chi.Router) {
	r.Route("/ipam", func(r chi.Router) {
		// An address plan describes the whole network, so it's for users who can see the whole network.
		r.Use(requireUnscoped)
		manage := requirePermission(auth.PermIPAMManage)
		r.Get("/sections", s.handleIPAMSections)
		r.With(manage).Post("/sections", s.handleSaveIPAMSection)
		r.With(manage, validParam("itemID")).Put("/sections/{itemID}", s.handleSaveIPAMSection)
		r.With(manage, validParam("itemID")).Delete("/sections/{itemID}", s.handleDeleteIPAMSection)
		r.Get("/vrfs", s.handleIPAMVRFs)
		r.With(manage).Post("/vrfs", s.handleSaveIPAMVRF)
		r.With(manage, validParam("itemID")).Put("/vrfs/{itemID}", s.handleSaveIPAMVRF)
		r.With(manage, validParam("itemID")).Delete("/vrfs/{itemID}", s.handleDeleteIPAMVRF)
		r.Get("/vlans", s.handleIPAMVLANs)
		r.With(manage).Post("/vlans", s.handleSaveIPAMVLAN)
		r.With(manage, validParam("itemID")).Put("/vlans/{itemID}", s.handleSaveIPAMVLAN)
		r.With(manage, validParam("itemID")).Delete("/vlans/{itemID}", s.handleDeleteIPAMVLAN)
		r.Get("/subnets", s.handleIPAMSubnets)
		r.With(manage).Post("/subnets", s.handleAddIPAMSubnet)
		r.Get("/export.csv", s.handleIPAMExport)
		r.With(validParam("itemID")).Get("/subnets/{itemID}", s.handleGetIPAMSubnet)
		r.With(validParam("itemID")).Get("/subnets/{itemID}/changes", s.handleIPAMChanges)
		r.With(validParam("itemID")).Get("/subnets/{itemID}/export.csv", s.handleIPAMExport)
		r.With(manage, validParam("itemID")).Put("/subnets/{itemID}", s.handleUpdateIPAMSubnet)
		r.With(manage, validParam("itemID")).Delete("/subnets/{itemID}", s.handleDeleteIPAMSubnet)
		r.With(manage, validParam("itemID")).Post("/subnets/{itemID}/scan", s.handleScanIPAMSubnet)
		r.With(manage, validParam("itemID")).Post("/subnets/{itemID}/next", s.handleIPAMNext)
		r.With(manage).Post("/addresses", s.handleAddIPAMAddress)
		r.With(manage, validParam("itemID")).Put("/addresses/{itemID}", s.handleUpdateIPAMAddress)
		r.With(manage, validParam("itemID")).Delete("/addresses/{itemID}", s.handleDeleteIPAMAddress)
		r.With(manage).Post("/import", s.handleIPAMImport)
		r.With(manage).Post("/addresses/bulk", s.handleIPAMBulk)
		r.Get("/lookup", s.handleIPAMLookup)
		r.Get("/check", s.handleIPAMCheck)
		r.With(manage, validParam("itemID")).Post("/addresses/{itemID}/dns", s.handleIPAMAddressDNS)
		r.With(manage, validParam("itemID")).Post("/subnets/{itemID}/dns", s.handleIPAMSubnetDNS)
		r.With(validParam("itemID")).Get("/subnets/{itemID}/space", s.handleIPAMSpace)
		r.Get("/clients", s.handleIPAMClients)
		r.With(manage).Post("/clients", s.handleSaveIPAMClient)
		r.With(manage, validParam("itemID")).Put("/clients/{itemID}", s.handleSaveIPAMClient)
		r.With(manage, validParam("itemID")).Delete("/clients/{itemID}", s.handleDeleteIPAMClient)
		r.With(validParam("itemID")).Get("/clients/{itemID}/workspace", s.handleWorkspace)
		r.With(validParam("itemID")).Get("/clients/{itemID}/rules", s.handleWorkspaceRules)
		r.With(manage, validParam("itemID")).Put("/clients/{itemID}/rules", s.handleSaveWorkspaceRules)
		r.Get("/affected", s.handleAffected)
		r.With(manage, validParam("itemID"), validParam("memberID")).Put("/clients/{itemID}/devices/{memberID}", s.handleWorkspaceMember("device", true))
		r.With(manage, validParam("itemID"), validParam("memberID")).Delete("/clients/{itemID}/devices/{memberID}", s.handleWorkspaceMember("device", false))
		r.With(manage, validParam("itemID"), validParam("memberID")).Put("/clients/{itemID}/ports/{memberID}", s.handleWorkspaceMember("port", true))
		r.With(manage, validParam("itemID"), validParam("memberID")).Delete("/clients/{itemID}/ports/{memberID}", s.handleWorkspaceMember("port", false))
		r.Get("/services", s.handleIPAMServices)
		r.With(manage).Post("/services", s.handleSaveIPAMService)
		r.With(manage, validParam("itemID")).Put("/services/{itemID}", s.handleSaveIPAMService)
		r.With(manage, validParam("itemID")).Delete("/services/{itemID}", s.handleDeleteIPAMService)
		r.Get("/fields", s.handleIPAMFields)
		r.With(manage).Post("/fields", s.handleSaveIPAMField)
		r.With(manage, validParam("itemID")).Put("/fields/{itemID}", s.handleSaveIPAMField)
		r.With(manage, validParam("itemID")).Delete("/fields/{itemID}", s.handleDeleteIPAMField)
		r.With(validParam("itemID")).Get("/linked/{kind}/{itemID}", s.handleIPAMLinked)
		r.With(manage).Post("/discover", s.handleIPAMDiscover)
	})
}

func (s *Server) ipamStore() *ipam.Store { return ipam.NewStore(s.dbPool()) }

func ipamActor(r *http.Request) ipam.Actor {
	return ipam.Actor{User: userFrom(r.Context()), IP: clientOf(r).IP}
}

func (s *Server) ipamError(w http.ResponseWriter, action string, err error) {
	var form auth.FormError
	switch {
	case errors.Is(err, ipam.ErrNotFound):
		writeError(w, http.StatusNotFound, "That no longer exists.")
	case errors.Is(err, ipam.ErrScanRunning):
		writeError(w, http.StatusConflict, "A scan of this subnet is already running.")
	case errors.As(err, &form):
		writeError(w, http.StatusBadRequest, form.Error())
	default:
		s.fail(w, action, err)
	}
}

// ipamReply sends a list or a thing, or says what went wrong.
func ipamReply[T any](s *Server, w http.ResponseWriter, action string, value T, err error) {
	if err != nil {
		s.ipamError(w, action, err)
		return
	}
	writeJSON(w, http.StatusOK, value)
}

func (s *Server) ipamSaved(w http.ResponseWriter, action, id string, err error) {
	if err != nil {
		s.ipamError(w, action, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (s *Server) ipamDone(w http.ResponseWriter, action string, err error) {
	if err != nil {
		s.ipamError(w, action, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleIPAMSections(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().Sections(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list sections", list, err)
}

func (s *Server) handleSaveIPAMSection(w http.ResponseWriter, r *http.Request) {
	var in ipam.Section
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().SaveSection(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in)
	s.ipamSaved(w, "save section", id, err)
}

func (s *Server) handleDeleteIPAMSection(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete section", s.ipamStore().DeleteSection(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMVRFs(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().VRFs(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list VRFs", list, err)
}

func (s *Server) handleSaveIPAMVRF(w http.ResponseWriter, r *http.Request) {
	var in ipam.VRF
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().SaveVRF(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in)
	s.ipamSaved(w, "save VRF", id, err)
}

func (s *Server) handleDeleteIPAMVRF(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete VRF", s.ipamStore().DeleteVRF(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMVLANs(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().VLANs(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list VLANs", list, err)
}

func (s *Server) handleSaveIPAMVLAN(w http.ResponseWriter, r *http.Request) {
	var in ipam.VLAN
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().SaveVLAN(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in)
	s.ipamSaved(w, "save VLAN", id, err)
}

func (s *Server) handleDeleteIPAMVLAN(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete VLAN", s.ipamStore().DeleteVLAN(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMSubnets(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().Subnets(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list subnets", list, err)
}

func (s *Server) handleAddIPAMSubnet(w http.ResponseWriter, r *http.Request) {
	var in ipam.SubnetInput
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().AddSubnet(r.Context(), ipamActor(r), in)
	s.ipamSaved(w, "add subnet", id, err)
}

func (s *Server) handleGetIPAMSubnet(w http.ResponseWriter, r *http.Request) {
	detail, err := s.ipamStore().GetSubnet(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"))
	ipamReply(s, w, "read subnet", detail, err)
}

func (s *Server) handleIPAMChanges(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().Changes(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"))
	ipamReply(s, w, "read changes", list, err)
}

func (s *Server) handleIPAMExport(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="nocone-ipam.csv"`)
	if err := s.ipamStore().WriteCSV(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"), w); err != nil {
		slog.Error("export address plan", "error", err)
	}
}

func (s *Server) handleUpdateIPAMSubnet(w http.ResponseWriter, r *http.Request) {
	var in ipam.SubnetInput
	if !decodeJSON(w, r, &in) {
		return
	}
	s.ipamDone(w, "change subnet", s.ipamStore().UpdateSubnet(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in))
}

func (s *Server) handleDeleteIPAMSubnet(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete subnet", s.ipamStore().DeleteSubnet(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleScanIPAMSubnet(w http.ResponseWriter, r *http.Request) {
	store, tenant, id := s.ipamStore(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID")
	prefix, err := store.StartScan(r.Context(), tenant, id)
	if err != nil {
		s.ipamError(w, "start scan", err)
		return
	}
	probe := s.ipamProbe
	if probe == nil {
		probe = poller.Probe
	}
	// It outlives this request, and StartScan has claimed the subnet.
	go func() {
		if err := store.RunScan(context.Background(), tenant, id, prefix, probe); err != nil {
			slog.Error("scan subnet", "subnet", id, "error", err)
		}
	}()
	w.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleIPAMNext(w http.ResponseWriter, r *http.Request) {
	var in ipam.AddressInput
	if !decodeJSON(w, r, &in) {
		return
	}
	in.SubnetID = chi.URLParam(r, "itemID")
	address, err := s.ipamStore().ReserveNext(r.Context(), ipamActor(r), in)
	if err != nil {
		s.ipamError(w, "reserve address", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"address": address})
}

func (s *Server) handleAddIPAMAddress(w http.ResponseWriter, r *http.Request) {
	var in ipam.AddressInput
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().AddAddress(r.Context(), ipamActor(r), in)
	s.ipamSaved(w, "add address", id, err)
}

func (s *Server) handleUpdateIPAMAddress(w http.ResponseWriter, r *http.Request) {
	var in ipam.AddressInput
	if !decodeJSON(w, r, &in) {
		return
	}
	s.ipamDone(w, "change address", s.ipamStore().UpdateAddress(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in))
}

func (s *Server) handleDeleteIPAMAddress(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete address", s.ipamStore().DeleteAddress(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMImport(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CSV string `json:"csv"`
	}
	if !decodeLargeJSON(w, r, &in, 32<<20) {
		return
	}
	result, err := s.ipamStore().Import(r.Context(), ipamActor(r), in.CSV)
	ipamReply(s, w, "import", result, err)
}

func (s *Server) handleIPAMDiscover(w http.ResponseWriter, r *http.Request) {
	result, err := s.ipamStore().Discover(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "discover addresses", result, err)
}

func (s *Server) handleIPAMBulk(w http.ResponseWriter, r *http.Request) {
	var in ipam.BulkChange
	if !decodeLargeJSON(w, r, &in, 32<<20) {
		return
	}
	for _, id := range in.IDs {
		if !uuidPattern.MatchString(id) {
			writeError(w, http.StatusBadRequest, "Choose addresses from the list.")
			return
		}
	}
	changed, err := s.ipamStore().Bulk(r.Context(), ipamActor(r), in)
	ipamReply(s, w, "change addresses", map[string]int{"changed": changed}, err)
}

// handleIPAMCheck lists what in the plan needs a person. days is how long an address must go unseen.
func (s *Server) handleIPAMCheck(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil || days < 1 || days > 3650 {
		days = 30
	}
	check, err := s.ipamStore().Check(r.Context(), userFrom(r.Context()).TenantID, days)
	ipamReply(s, w, "check the address plan", check, err)
}

func (s *Server) handleIPAMSpace(w http.ResponseWriter, r *http.Request) {
	level, _ := strconv.Atoi(r.URL.Query().Get("level"))
	space, err := s.ipamStore().GetSpace(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"), level)
	ipamReply(s, w, "read free space", space, err)
}

func (s *Server) handleIPAMClients(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().Clients(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list clients", list, err)
}

func (s *Server) handleSaveIPAMClient(w http.ResponseWriter, r *http.Request) {
	var in ipam.Client
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().SaveClient(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in)
	s.ipamSaved(w, "save client", id, err)
}

func (s *Server) handleDeleteIPAMClient(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete client", s.ipamStore().DeleteClient(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMServices(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().Services(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list services", list, err)
}

func (s *Server) handleSaveIPAMService(w http.ResponseWriter, r *http.Request) {
	var in ipam.Service
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().SaveService(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in)
	s.ipamSaved(w, "save service", id, err)
}

func (s *Server) handleDeleteIPAMService(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete service", s.ipamStore().DeleteService(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMFields(w http.ResponseWriter, r *http.Request) {
	list, err := s.ipamStore().Fields(r.Context(), userFrom(r.Context()).TenantID)
	ipamReply(s, w, "list fields", list, err)
}

func (s *Server) handleSaveIPAMField(w http.ResponseWriter, r *http.Request) {
	var in ipam.Field
	if !decodeJSON(w, r, &in) {
		return
	}
	id, err := s.ipamStore().SaveField(r.Context(), ipamActor(r), chi.URLParam(r, "itemID"), in)
	s.ipamSaved(w, "save field", id, err)
}

func (s *Server) handleDeleteIPAMField(w http.ResponseWriter, r *http.Request) {
	s.ipamDone(w, "delete field", s.ipamStore().DeleteField(r.Context(), ipamActor(r), chi.URLParam(r, "itemID")))
}

func (s *Server) handleIPAMLinked(w http.ResponseWriter, r *http.Request) {
	linked, err := s.ipamStore().LinkedTo(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "kind"), chi.URLParam(r, "itemID"))
	ipamReply(s, w, "read links", linked, err)
}

func (s *Server) ipamDNS(server string) (ipam.Resolver, error) {
	if s.ipamResolver != nil {
		return s.ipamResolver, nil
	}
	return ipam.ResolverFor(server)
}

func (s *Server) handleIPAMLookup(w http.ResponseWriter, r *http.Request) {
	server := r.URL.Query().Get("server")
	// Choosing the server makes this one send packets where someone says, so it needs more than viewing.
	if server != "" && !userFrom(r.Context()).Can(auth.PermIPAMManage) {
		writeError(w, http.StatusForbidden, "Your role doesn't allow choosing a DNS server.")
		return
	}
	resolver, err := s.ipamDNS(server)
	if err != nil {
		s.ipamError(w, "start lookup", err)
		return
	}
	result, err := ipam.Lookup(r.Context(), resolver, r.URL.Query().Get("q"), server)
	ipamReply(s, w, "look up", result, err)
}

func (s *Server) handleIPAMAddressDNS(w http.ResponseWriter, r *http.Request) {
	resolver, err := s.ipamDNS("")
	if err != nil {
		s.ipamError(w, "start lookup", err)
		return
	}
	checked, err := s.ipamStore().CheckDNS(r.Context(), userFrom(r.Context()).TenantID, "", chi.URLParam(r, "itemID"), resolver, time.Now())
	ipamReply(s, w, "check DNS", map[string]int{"checked": checked}, err)
}

func (s *Server) handleIPAMSubnetDNS(w http.ResponseWriter, r *http.Request) {
	resolver, err := s.ipamDNS("")
	if err != nil {
		s.ipamError(w, "start lookup", err)
		return
	}
	checked, err := s.ipamStore().CheckDNS(r.Context(), userFrom(r.Context()).TenantID, chi.URLParam(r, "itemID"), "", resolver, time.Now())
	ipamReply(s, w, "check DNS", map[string]int{"checked": checked}, err)
}
