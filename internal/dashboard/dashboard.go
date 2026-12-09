package dashboard

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/mux"
	"github.com/mtavano/golden-gate/internal/auth"
	internalConfig "github.com/mtavano/golden-gate/internal/config"
	"github.com/mtavano/golden-gate/internal/dashboard/views"
	"github.com/mtavano/golden-gate/internal/middleware"
	"github.com/mtavano/golden-gate/internal/service"
)

const (
	defaultPageSize   = 50
	defaultRangeHours = 24
	defaultDateLayout = "2006-01-02T15:04"
	fallbackTimeZone  = "America/Santiago"
)

type Handler struct {
	requestSvc *service.RequestSvc
	cfgMgr     *internalConfig.Manager
	admin      *auth.Admin
	sessions   *auth.Sessions
	loc        *time.Location
	// storageWarning, when set, is shown on every page: data is not
	// persistent and will be lost on the next deploy.
	storageWarning string
}

func NewHandler(requestSvc *service.RequestSvc, cfgMgr *internalConfig.Manager) *Handler {
	loc, err := time.LoadLocation(fallbackTimeZone)
	if err != nil {
		loc = time.UTC
	}
	return &Handler{
		requestSvc: requestSvc,
		cfgMgr:     cfgMgr,
		loc:        loc,
	}
}

// SetLocation overrides the timezone used for display. Returns the handler to
// allow chaining from main.
func (h *Handler) SetLocation(tz string) *Handler {
	if tz == "" {
		return h
	}
	loc, err := time.LoadLocation(tz)
	if err == nil {
		h.loc = loc
	}
	return h
}

// WithAdmin enables the account page and the "default password" warning.
func (h *Handler) WithAdmin(a *auth.Admin) *Handler {
	h.admin = a
	return h
}

// WithStorageWarning shows msg on the dashboard pages (ephemeral storage).
func (h *Handler) WithStorageWarning(msg string) *Handler {
	h.storageWarning = msg
	return h
}

// WithSessions enables the login form and session cookies.
func (h *Handler) WithSessions(s *auth.Sessions) *Handler {
	h.sessions = s
	return h
}

// LoginGetHandler renders the login form, or skips it if already logged in.
func (h *Handler) LoginGetHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := auth.SafeNext(r.URL.Query().Get("next"))
		if h.sessions.Valid(r) {
			http.Redirect(w, r, next, http.StatusSeeOther)
			return
		}
		h.renderLogin(w, r, http.StatusOK, views.LoginView{Next: next})
	})
}

// LoginPostHandler checks the credentials and starts a session.
func (h *Handler) LoginPostHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.parseForm(w, r) {
			return
		}
		user := r.FormValue("user")
		next := auth.SafeNext(r.FormValue("next"))
		if !h.admin.Check(user, r.FormValue("password")) {
			// Slow down guessing; bcrypt alone is not enough on short paths.
			time.Sleep(time.Second)
			h.renderLogin(w, r, http.StatusUnauthorized, views.LoginView{
				Next:  next,
				User:  user,
				Error: "Usuario o clave incorrectos.",
			})
			return
		}
		h.sessions.Issue(w, r)
		http.Redirect(w, r, next, http.StatusSeeOther)
	})
}

// LogoutHandler ends the session.
func (h *Handler) LogoutHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.sessions.Clear(w, r)
		http.Redirect(w, r, "/dashboard/login", http.StatusSeeOther)
	})
}

func (h *Handler) renderLogin(w http.ResponseWriter, r *http.Request, status int, v views.LoginView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	views.Login(v).Render(r.Context(), w)
}

// usingBootstrapPassword reports whether the password was never changed from
// the dashboard (still EDITOR_PASS or the generated one).
func (h *Handler) usingBootstrapPassword() bool {
	return h.admin != nil && h.admin.Source() != auth.SourcePanel
}

// AccountGetHandler renders the change-password form at /dashboard/account.
func (h *Handler) AccountGetHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.renderAccount(w, r, http.StatusOK, "", false)
	})
}

// AccountPostHandler changes the admin password.
func (h *Handler) AccountPostHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !h.parseForm(w, r) {
			return
		}
		err := h.admin.ChangePassword(r.FormValue("current"), r.FormValue("new"), r.FormValue("confirm"))
		if err != nil {
			h.renderAccount(w, r, http.StatusUnprocessableEntity, err.Error(), false)
			return
		}
		// The password fingerprint changed, which logged out every session.
		// Re-issue this one so the admin who changed it stays in.
		if h.sessions != nil {
			h.sessions.Issue(w, r)
		}
		h.renderAccount(w, r, http.StatusOK, "", true)
	})
}

func (h *Handler) renderAccount(w http.ResponseWriter, r *http.Request, status int, errMsg string, changed bool) {
	if h.admin == nil {
		http.Error(w, "account management disabled", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	views.Account(views.AccountView{
		User:              h.admin.User(),
		Source:            string(h.admin.Source()),
		MinLength:         auth.MinPasswordLength,
		Error:             errMsg,
		Changed:           changed,
		BootstrapPassword: h.usingBootstrapPassword(),
	}).Render(r.Context(), w)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	stats, err := h.requestSvc.CountByService()
	if err != nil {
		http.Error(w, "Error fetching stats: "+err.Error(), http.StatusInternalServerError)
		return
	}

	cards := make([]views.ServiceCard, 0, len(h.cfgMgr.Current().Services)+len(stats))
	for name, svc := range h.cfgMgr.Current().Services {
		s := stats[name]
		cards = append(cards, views.ServiceCard{
			Name:          name,
			BasePrefix:    svc.BasePrefix,
			Target:        svc.Target,
			Count:         s.Count,
			LastRequestAt: s.LastRequestAt,
		})
		delete(stats, name)
	}

	// Anything left in stats has data but no matching service in the current
	// configs/service.json — show as an orphan card so the count is visible.
	for name, s := range stats {
		cards = append(cards, views.ServiceCard{
			Name:          name,
			Count:         s.Count,
			LastRequestAt: s.LastRequestAt,
			Orphan:        true,
		})
	}

	sort.Slice(cards, func(i, j int) bool {
		if cards[i].Orphan != cards[j].Orphan {
			return !cards[i].Orphan
		}
		return cards[i].Name < cards[j].Name
	})

	views.Dashboard(cards, h.loc, h.usingBootstrapPassword(), h.storageWarning).Render(r.Context(), w)
}

// ExploreHandler returns the handler for /dashboard/services/{name}.
func (h *Handler) ExploreHandler() http.Handler {
	return http.HandlerFunc(h.explore)
}

func (h *Handler) explore(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	svc, configured := h.cfgMgr.Current().Services[name]
	if !configured && name != "unknown" {
		http.NotFound(w, r)
		return
	}

	now := time.Now().In(h.loc)
	to := h.parseLocalTime(r.URL.Query().Get("to"), now)
	from := h.parseLocalTime(r.URL.Query().Get("from"), to.Add(-defaultRangeHours*time.Hour))

	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if page < 1 {
		page = 1
	}

	fromUTC := from.UTC()
	toUTC := to.UTC()
	offset := (page - 1) * defaultPageSize

	requests, err := h.requestSvc.GetRequestsByService(name, fromUTC, toUTC, defaultPageSize+1, offset)
	if err != nil {
		http.Error(w, "Error fetching requests: "+err.Error(), http.StatusInternalServerError)
		return
	}

	hasNext := len(requests) > defaultPageSize
	if hasNext {
		requests = requests[:defaultPageSize]
	}

	count, err := h.requestSvc.CountRequestsByService(name, fromUTC, toUTC)
	if err != nil {
		http.Error(w, "Error counting requests: "+err.Error(), http.StatusInternalServerError)
		return
	}

	view := views.ExploreView{
		ServiceName: name,
		BasePrefix:  svc.BasePrefix,
		Target:      svc.Target,
		Requests:    requests,
		Count:       count,
		From:        from,
		To:          to,
		Page:        page,
		PageSize:    defaultPageSize,
		HasNext:     hasNext,
		Location:    h.loc,
	}
	views.Explore(view).Render(r.Context(), w)
}

// parseLocalTime parses a "datetime-local" input string in the handler's
// timezone. Returns fallback if parsing fails.
func (h *Handler) parseLocalTime(s string, fallback time.Time) time.Time {
	if s == "" {
		return fallback
	}
	t, err := time.ParseInLocation(defaultDateLayout, s, h.loc)
	if err != nil {
		return fallback
	}
	return t
}

// EditorGetHandler renders the routes manager at /dashboard/config.
func (h *Handler) EditorGetHandler() http.Handler {
	return http.HandlerFunc(h.editorGet)
}

// EditorPostHandler replaces the whole service.json with the raw JSON sent in
// the "content" form field (advanced mode).
func (h *Handler) EditorPostHandler() http.Handler {
	return http.HandlerFunc(h.editorPost)
}

// RouteSaveHandler creates a route, or updates/renames the one named in the
// "original_name" form field.
func (h *Handler) RouteSaveHandler() http.Handler {
	return http.HandlerFunc(h.routeSave)
}

// RouteDeleteHandler removes the route named in the "name" form field.
func (h *Handler) RouteDeleteHandler() http.Handler {
	return http.HandlerFunc(h.routeDelete)
}

var (
	routeNameRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	flashes     = map[string]string{
		"created": "Ruta creada y activa.",
		"updated": "Ruta actualizada y activa.",
		"deleted": "Ruta eliminada.",
		"saved":   "Configuración guardada y aplicada.",
	}
)

// editorView builds the page state from the live config.
func (h *Handler) editorView() views.EditorView {
	services := h.cfgMgr.Current().Services
	routes := make([]views.RouteRow, 0, len(services))
	for name, sc := range services {
		routes = append(routes, views.RouteRow{Name: name, BasePrefix: sc.BasePrefix, Target: sc.Target})
	}
	sort.Slice(routes, func(i, j int) bool { return routes[i].Name < routes[j].Name })

	content, _ := json.MarshalIndent(services, "", "  ")
	return views.EditorView{
		Storage:           h.cfgMgr.Location(),
		StorageWarning:    h.storageWarning,
		Routes:            routes,
		Content:           string(content),
		TokenHeader:       middleware.GatewayTokenHeader,
		BootstrapPassword: h.usingBootstrapPassword(),
	}
}

func (h *Handler) renderEditor(w http.ResponseWriter, r *http.Request, status int, mutate func(*views.EditorView)) {
	v := h.editorView()
	if mutate != nil {
		mutate(&v)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	views.Editor(v).Render(r.Context(), w)
}

func (h *Handler) editorGet(w http.ResponseWriter, r *http.Request) {
	h.renderEditor(w, r, http.StatusOK, func(v *views.EditorView) {
		v.Success = flashes[r.URL.Query().Get("ok")]
	})
}

func (h *Handler) parseForm(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Error parsing form: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func (h *Handler) editorPost(w http.ResponseWriter, r *http.Request) {
	if !h.parseForm(w, r) {
		return
	}
	content := r.FormValue("content")

	var services map[string]internalConfig.ServiceConfig
	err := json.Unmarshal([]byte(content), &services)
	if err != nil {
		err = fmt.Errorf("JSON inválido: %w", err)
	} else {
		err = h.cfgMgr.Update(func(cur map[string]internalConfig.ServiceConfig) error {
			clear(cur)
			maps.Copy(cur, services)
			return nil
		})
	}
	if err != nil {
		h.renderEditor(w, r, http.StatusUnprocessableEntity, func(v *views.EditorView) {
			v.Error = err.Error()
			v.Content = content
			v.AdvancedOpen = true
		})
		return
	}
	http.Redirect(w, r, "/dashboard/config?ok=saved", http.StatusSeeOther)
}

// normalizeRoute trims user input and drops a trailing slash on the prefix,
// so "/buda/" and "/buda" mean the same route.
func normalizeRoute(name, prefix, target string) views.RouteRow {
	prefix = strings.TrimSpace(prefix)
	if len(prefix) > 1 {
		prefix = strings.TrimRight(prefix, "/")
	}
	return views.RouteRow{
		Name:       strings.TrimSpace(name),
		BasePrefix: prefix,
		Target:     strings.TrimSpace(target),
	}
}

func (h *Handler) routeSave(w http.ResponseWriter, r *http.Request) {
	if !h.parseForm(w, r) {
		return
	}
	original := r.FormValue("original_name")
	row := normalizeRoute(r.FormValue("name"), r.FormValue("base_prefix"), r.FormValue("target"))

	err := h.cfgMgr.Update(func(services map[string]internalConfig.ServiceConfig) error {
		if !routeNameRe.MatchString(row.Name) {
			return fmt.Errorf("el nombre %q solo puede tener letras, números, - y _ (máx. 64)", row.Name)
		}
		if original != "" {
			if _, ok := services[original]; !ok {
				return fmt.Errorf("la ruta %q ya no existe (¿la borró alguien más?)", original)
			}
		}
		if row.Name != original {
			if _, taken := services[row.Name]; taken {
				return fmt.Errorf("ya existe una ruta llamada %q", row.Name)
			}
			delete(services, original)
		}
		services[row.Name] = internalConfig.ServiceConfig{BasePrefix: row.BasePrefix, Target: row.Target}
		return nil
	})
	if err != nil {
		h.renderEditor(w, r, http.StatusUnprocessableEntity, func(v *views.EditorView) {
			v.Error = err.Error()
			if original == "" {
				v.Draft = row
				return
			}
			// Keep what the user typed in the row they were editing.
			for i := range v.Routes {
				if v.Routes[i].Name == original {
					v.Routes[i] = row
					v.Routes[i].Original = original
				}
			}
		})
		return
	}

	flash := "updated"
	if original == "" {
		flash = "created"
	}
	http.Redirect(w, r, "/dashboard/config?ok="+flash, http.StatusSeeOther)
}

func (h *Handler) routeDelete(w http.ResponseWriter, r *http.Request) {
	if !h.parseForm(w, r) {
		return
	}
	name := r.FormValue("original_name")
	err := h.cfgMgr.Update(func(services map[string]internalConfig.ServiceConfig) error {
		if _, ok := services[name]; !ok {
			return fmt.Errorf("la ruta %q no existe", name)
		}
		delete(services, name)
		return nil
	})
	if err != nil {
		h.renderEditor(w, r, http.StatusUnprocessableEntity, func(v *views.EditorView) { v.Error = err.Error() })
		return
	}
	http.Redirect(w, r, "/dashboard/config?ok=deleted", http.StatusSeeOther)
}
