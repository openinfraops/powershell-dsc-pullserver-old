package routes

import (
	"database/sql"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/api"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/auth"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/global"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/middleware"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/platform/staticassets"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/store"
	"github.com/openinfraops/powershell-dsc-pullserver/internal/web"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
)

// init registers the MIME types for the webfont file extensions that Go does
// not know by default. The web console vendors Font Awesome locally under
// /web/vendor/, and the CSS loads the .woff/.woff2/.ttf/.eot files through
// url(). Without a registered type, http.FileServer would serve them as
// application/octet-stream, which some browsers refuse to load as a font.
func init() {
	fontTypes := map[string]string{
		".woff":  "font/woff",
		".woff2": "font/woff2",
		".ttf":   "font/ttf",
		".otf":   "font/otf",
		".eot":   "application/vnd.ms-fontobject",
	}
	for ext, typ := range fontTypes {
		mime.AddExtensionType(ext, typ)
	}
}

// cacheControlForAsset returns the Cache-Control header for a static asset
// served under /web/, given the cleaned relative path (e.g. "vendor/adminlte/
// adminlte.min.css" or "style.css") and whether the request carried a
// cache-busting version.
//
//   - Versioned assets (a template rendered them through {{asset}}, so the URL
//     changes whenever the content changes) are immutable: the browser caches
//     them forever and a new release simply references new URLs, so there is no
//     re-validation on every page navigation and no risk of serving a stale file.
//   - Vendored third-party libraries are pinned by version and rarely change, so
//     they get a long max-age instead of re-validating on every navigation.
//   - The app's own assets are re-validated on each load so a new release never
//     serves stale JS/CSS when they are requested without a cache-buster.
func cacheControlForAsset(relativePath string, versioned bool) string {
	if versioned {
		return "public, max-age=31536000, immutable"
	}
	if strings.HasPrefix(relativePath, "vendor/") {
		return "public, max-age=2592000, must-revalidate"
	}
	return "no-cache, must-revalidate"
}

// RegisterWebRoutes sets up all web/API endpoints on the provided mux
func RegisterWebRoutes(mux *http.ServeMux, dbConn *sql.DB, jwtAuthMiddleware func(http.Handler) http.Handler, samlMiddleware http.Handler, webFS fs.FS) {
	// Per-domain stores (OPT6/F24), built here and injected into the handlers so
	// they hold no sql.DB handle and never reach for the process-wide pool.
	driver := ""
	if global.AppConfig != nil {
		driver = global.AppConfig.Database.Driver
	}
	nodeStore := db.NewNodeStore(dbConn, driver)

	// Handler for the admin audit page
	// Admin-only middleware for user management
	adminOnly := func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !auth.IsAdmin(r, dbConn) {
				// The user is already authenticated (jwtAuthMiddleware runs
				// first), so being refused here means "authenticated but not
				// admin". Return 403, not 401: the web client treats any 401 as
				// an expired/invalid session and force-redirects to login, which
				// would log the user out on every denied admin action.
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			next.ServeHTTP(w, r)
		})
	}

	// Render access denied page (must be defined before use). It is rendered
	// with an explicit empty active menu so the sidebar highlights no item: the
	// page should not reveal which admin route the user attempted to reach.
	renderDenied := func(w http.ResponseWriter, r *http.Request) {
		web.RenderPageWithMenu(w, r, "access_denied.tmpl", "Access Denied", "")
	}
	// Endpoint for the list of available user role profiles
	mux.Handle("GET /api/v1/user_roles", jwtAuthMiddleware(http.HandlerFunc(api.UserRolesHandler())))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/" {
			http.Redirect(w, r, "/web", http.StatusFound)
			return
		}
		web.NotFoundHandler(w, r)
	})
	// Monitoring endpoints. /health is unauthenticated (for load balancers and
	// health checks); /metrics is gated by web_ui.metrics_token or a valid user
	// API token (the same {TOKEN_API} used by /api/v1/*).
	mux.Handle("GET /health", api.HealthHandler(dbConn))
	mux.Handle("GET /metrics", api.MetricsHandler(dbConn))
	mux.Handle("GET /api/v1/about", jwtAuthMiddleware(http.HandlerFunc(api.AboutAPIHandler(dbConn))))
	mux.Handle("GET /api/v1/my", jwtAuthMiddleware(http.HandlerFunc(api.MyUserInfoHandler(dbConn))))
	mux.Handle("/web/profile", web.WebJWTAuthMiddleware(http.HandlerFunc(web.ProfileHandler)))
	// User API tokens
	mux.Handle("GET /api/v1/users/{id}/tokens", jwtAuthMiddleware(http.HandlerFunc(api.ListUserAPITokensHandler(dbConn))))
	mux.Handle("POST /api/v1/users/{id}/tokens", jwtAuthMiddleware(http.HandlerFunc(api.CreateUserAPITokenHandler(dbConn))))
	mux.Handle("POST /api/v1/users/{id}/tokens/{tokenid}/revoke", jwtAuthMiddleware(http.HandlerFunc(api.RevokeUserAPITokenHandler(dbConn))))
	mux.Handle("DELETE /api/v1/users/{id}/tokens/{tokenid}", jwtAuthMiddleware(http.HandlerFunc(api.DeleteUserAPITokenHandler(dbConn))))
	// SAML endpoints
	mux.Handle("GET /api/v1/saml/userinfo", http.HandlerFunc(api.SAMLUserInfoHandler))
	mux.Handle("GET /api/v1/saml/enabled", http.HandlerFunc(api.SAMLStatusHandler))
	// SAML config management (admin only)
	mux.Handle("GET /api/v1/saml/config", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SAMLConfigAPIHandler))))
	mux.Handle("PUT /api/v1/saml/config", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SAMLConfigAPIHandler))))
	mux.Handle("POST /api/v1/saml/upload_sp_keycert", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SAMLUploadSPKeyCertHandler))))
	mux.Handle("GET /api/v1/scheduler/config", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerConfigAPIHandler))))
	mux.Handle("PUT /api/v1/scheduler/config", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerConfigAPIHandler))))
	mux.Handle("GET /api/v1/dsc/settings", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.DscSettingsAPIHandler))))
	mux.Handle("PUT /api/v1/dsc/settings", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.DscSettingsAPIHandler))))
	mux.Handle("POST /api/v1/dsc/settings/persistent-rule/apply", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.PersistentRuleApplyHandler))))
	mux.Handle("POST /api/v1/dsc/settings/non-persistent-rule/apply", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.NonPersistentRuleApplyHandler))))
	// Deployment groups (rings) — admin only.
	mux.Handle("GET /api/v1/groups", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupListHandler))))
	mux.Handle("GET /api/v1/groups/overlaps", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupOverlapsHandler))))
	mux.Handle("POST /api/v1/groups", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupCreateHandler))))
	mux.Handle("GET /api/v1/groups/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupGetHandler))))
	mux.Handle("POST /api/v1/groups/{id}/sync", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupSyncHandler))))
	mux.Handle("PUT /api/v1/groups/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupUpdateHandler))))
	mux.Handle("DELETE /api/v1/groups/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupDeleteHandler))))
	mux.Handle("GET /api/v1/groups/{id}/rules", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupRulesListHandler))))
	mux.Handle("POST /api/v1/groups/{id}/rules", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupRuleCreateHandler))))
	mux.Handle("PUT /api/v1/groups/rules/{ruleId}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupRuleUpdateHandler))))
	mux.Handle("DELETE /api/v1/groups/rules/{ruleId}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupRuleDeleteHandler))))
	mux.Handle("GET /api/v1/groups/{id}/members", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GroupMembersListHandler))))
	mux.Handle("GET /api/v1/groups/orphaned", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.OrphanedGroupGetHandler))))
	mux.Handle("GET /api/v1/groups/orphaned/members", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.OrphanedMembersListHandler))))
	mux.Handle("GET /api/v1/agents/{id}/group", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentGroupGetHandler))))
	mux.Handle("PUT /api/v1/agents/{id}/group", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentGroupSetHandler))))

	// Progressive rollout (deployment rings / gate): the tracking overview and
	// gate history are readable by any authenticated user (the screen is shown
	// in the main nav to non-admin roles); force/freeze/policy/dependency
	// mutations are admin only, enforced both by the route middleware and in the
	// handler (defense in depth).
	mux.Handle("PUT /api/v1/rollout/pause", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutPauseHandler))))
	mux.Handle("GET /api/v1/rollout", jwtAuthMiddleware(http.HandlerFunc(api.RolloutOverviewHandler)))
	mux.Handle("GET /api/v1/rollout/gates/{id}/events", jwtAuthMiddleware(http.HandlerFunc(api.RolloutGateEventsHandler)))
	mux.Handle("POST /api/v1/rollout/gates/{id}/force", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutGateForceHandler))))
	mux.Handle("POST /api/v1/rollout/gates/{id}/freeze", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutGateFreezeHandler))))
	mux.Handle("POST /api/v1/rollout/gates/{id}/unfreeze", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutGateUnfreezeHandler))))
	mux.Handle("PUT /api/v1/rollout/groups/{id}/policy", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutPolicyHandler))))
	mux.Handle("GET /api/v1/rollout/groups/{id}/dependencies", jwtAuthMiddleware(http.HandlerFunc(api.RolloutDependenciesHandler)))
	mux.Handle("POST /api/v1/rollout/groups/{id}/dependencies", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutDependencyAddHandler))))
	mux.Handle("DELETE /api/v1/rollout/groups/{id}/dependencies/{depId}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RolloutDependencyRemoveHandler))))
	// Scheduler tasks and history are read-only and visible to any authenticated
	// user; execution (POST .../run) and configuration (GET/PUT .../config, which
	// may contain secrets) stay admin-only.
	mux.Handle("GET /api/v1/scheduler/tasks", jwtAuthMiddleware(http.HandlerFunc(api.SchedulerTasksAPIHandler)))
	mux.Handle("GET /api/v1/scheduler/tasks/{task}/history", jwtAuthMiddleware(http.HandlerFunc(api.SchedulerTaskHistoryAPIHandler)))
	mux.Handle("POST /api/v1/scheduler/cleanup/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunCleanupAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/release-check/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunReleaseCheckAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/configuration-repo/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunConfigurationRepoAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/agent-purge/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunAgentPurgeAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/configuration-version-cleanup/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunConfigurationVersionCleanupAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/ephemeral-node-cleanup/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunEphemeralNodeCleanupAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/logs/cleanup/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunLogCleanupAPIHandler))))
	mux.Handle("POST /api/v1/scheduler/index-maintenance/run", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SchedulerRunIndexMaintenanceAPIHandler))))
	// Web UI for SAML config (admin only)
	mux.Handle("GET /web/saml_config", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(web.WebSAMLConfigHandler))))
	mux.Handle("GET /web/scheduler", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebSchedulerConfigHandler)))
	mux.Handle("GET /web/admin/dsc_settings", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(web.WebDscSettingsHandler))))
	mux.Handle("GET /web/admin/groups", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(web.WebGroupsHandler))))
	mux.Handle("GET /web/admin/groups/{id}", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(web.WebGroupEditHandler))))
	// Progressive rollout tracking screen: readable by any authenticated user
	// (shown in the main nav, not the admin menu); mutating controls are hidden
	// for non-admin and refused by the API (defense in depth).
	mux.Handle("GET /web/admin/rollout", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebRolloutHandler)))
	mux.Handle("GET /web/admin/rollout/{id}", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebRolloutRingHandler)))
	// SAML endpoints dispatch through the LIVE runtime middleware (see
	// auth.CurrentSamlMiddleware). Disabling SAML or rotating IdP trust at
	// runtime therefore takes effect immediately: when SAML is disabled these
	// routes stop serving and the SAML authentication path is revoked.
	mux.HandleFunc("/saml/", samlServeCurrent)
	// API REST endpoints (agents, configs, reports, modules, properties, configuration_models, users, login)
	mux.Handle("GET /api/v1/agents", jwtAuthMiddleware(http.HandlerFunc(api.GetAgentsHandler)))
	mux.Handle("GET /api/v1/agents/export", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ExportAgentsCSVHandler))))
	mux.Handle("GET /api/v1/search", jwtAuthMiddleware(http.HandlerFunc(api.GlobalSearchHandler)))
	mux.Handle("GET /api/v1/agents/tags/options", jwtAuthMiddleware(http.HandlerFunc(api.AgentTagsOptionsHandler)))
	mux.Handle("POST /api/v1/agents/bulk/recompile", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.BulkAgentsRecompileHandler))))
	mux.Handle("POST /api/v1/agents/bulk/trash", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.BulkAgentsTrashHandler))))
	mux.Handle("POST /api/v1/agents/bulk/restore", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.BulkAgentsRestoreHandler))))
	mux.Handle("PUT /api/v1/agents/bulk/tags", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.BulkAgentsTagsHandler))))
	mux.Handle("POST /api/v1/agents/preenroll", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.PreEnrollAgentHandler))))
	mux.Handle("GET /api/v1/agents/{id}/configs", jwtAuthMiddleware(http.HandlerFunc(api.AgentConfigsAPIHandler)))
	mux.Handle("POST /api/v1/agents/{id}/configs", jwtAuthMiddleware(http.HandlerFunc(api.AgentConfigsAPIHandlerPostDelete)))
	mux.Handle("DELETE /api/v1/agents/{id}/configs", jwtAuthMiddleware(http.HandlerFunc(api.AgentConfigsAPIHandlerPostDelete)))
	mux.Handle("GET /api/v1/agents/{id}/reports", jwtAuthMiddleware(http.HandlerFunc(api.AgentReportsListHandler)))
	mux.Handle("GET /api/v1/agents/{id}/reports/export", jwtAuthMiddleware(http.HandlerFunc(api.ExportAgentReportsCSVHandler)))
	mux.Handle("GET /api/v1/agents/{id}/reports/latest", jwtAuthMiddleware(api.AgentReportsLatestHandler(nodeStore)))
	mux.Handle("GET /api/v1/agents/{id}/reports/{jobid}", jwtAuthMiddleware(api.AgentReportsByJobIdHandler(nodeStore)))
	mux.Handle("GET /api/v1/agents/{id}", jwtAuthMiddleware(http.HandlerFunc(api.AgentByIdAPIHandler)))
	mux.Handle("GET /api/v1/error_groups", jwtAuthMiddleware(http.HandlerFunc(api.ErrorGroupsListHandler)))
	mux.Handle("GET /api/v1/error_groups/{fingerprint}", jwtAuthMiddleware(http.HandlerFunc(api.ErrorGroupGetHandler)))
	mux.Handle("GET /api/v1/error_groups/{fingerprint}/nodes", jwtAuthMiddleware(http.HandlerFunc(api.ErrorGroupNodesHandler)))
	mux.Handle("PUT /api/v1/error_groups/{fingerprint}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ErrorGroupUpdateHandler))))
	mux.Handle("PUT /api/v1/error_groups/{fingerprint}/archive", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ErrorGroupArchiveHandler))))
	mux.Handle("GET /api/v1/drift_events", jwtAuthMiddleware(http.HandlerFunc(api.DriftEventsListHandler)))
	// Reviewable security notifications (tray + admin page).
	mux.Handle("GET /api/v1/notifications/summary", jwtAuthMiddleware(http.HandlerFunc(api.SecurityNotificationSummaryHandler)))
	mux.Handle("GET /api/v1/notifications", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SecurityNotificationListHandler))))
	mux.Handle("PUT /api/v1/notifications/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SecurityNotificationAcknowledgeHandler))))
	mux.Handle("POST /api/v1/modules/upload", jwtAuthMiddleware(http.HandlerFunc(api.ModuleUploadHandler(dbConn))))
	mux.Handle("GET /api/v1/modules", jwtAuthMiddleware(http.HandlerFunc(api.ModuleListHandler(dbConn))))
	mux.Handle("DELETE /api/v1/modules/delete", jwtAuthMiddleware(http.HandlerFunc(api.ModuleDeleteHandler(dbConn))))
	mux.Handle("GET /api/v1/properties", jwtAuthMiddleware(http.HandlerFunc(api.PropertiesListHandler)))
	mux.Handle("POST /api/v1/properties", jwtAuthMiddleware(http.HandlerFunc(api.PropertiesCreateHandler)))
	mux.Handle("GET /api/v1/properties/{id}", jwtAuthMiddleware(http.HandlerFunc(api.PropertiesGetHandler)))
	mux.Handle("PUT /api/v1/properties/{id}", jwtAuthMiddleware(http.HandlerFunc(api.PropertiesUpdateHandler)))
	mux.Handle("DELETE /api/v1/properties/{id}", jwtAuthMiddleware(http.HandlerFunc(api.PropertiesDeleteHandler)))
	mux.Handle("POST /api/v1/configuration_models", jwtAuthMiddleware(http.HandlerFunc(api.CreateConfigurationModelHandler)))
	mux.Handle("GET /api/v1/configuration_models", jwtAuthMiddleware(http.HandlerFunc(api.ListConfigurationModelsHandler)))
	mux.Handle("GET /api/v1/configuration_models/{id}", jwtAuthMiddleware(http.HandlerFunc(api.GetConfigurationModelHandler)))
	mux.Handle("PUT /api/v1/configuration_models/{id}", jwtAuthMiddleware(http.HandlerFunc(api.UpdateConfigurationModelHandler)))
	mux.Handle("DELETE /api/v1/configuration_models", jwtAuthMiddleware(http.HandlerFunc(api.DeleteConfigurationModelHandler)))
	mux.Handle("POST /api/v1/login", api.LoginHandler(dbConn))
	mux.Handle("POST /api/v1/logout", api.LogoutHandler())
	mux.HandleFunc("/web/login", WebLoginHandler)
	mux.Handle("/web/login/saml", samlRequireAccount(web.SAMLLoginHandler(dbConn)))
	mux.HandleFunc("/saml/login", samlServeCurrent)
	mux.HandleFunc("/saml/acs", samlServeCurrent)
	mux.HandleFunc("/saml/metadata", samlServeCurrent)

	webStatic := http.FileServer(http.FS(webFS))

	// Web GUI endpoints (login, index, static, node, modules, configuration_model, properties, users, user_edit, user_password)
	mux.Handle("/web", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebIndexHandler)))
	mux.Handle("/web/nodes", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebNodesHandler)))
	// Custom static file handler to prevent directory listing under /web/
	mux.Handle("/web/", http.StripPrefix("/web/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestedPath := strings.TrimSpace(r.URL.Path)
		if requestedPath == "" || requestedPath == "/" {
			web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebIndexHandler)).ServeHTTP(w, r)
			return
		}

		cleanPath := path.Clean("/" + requestedPath)
		relativePath := strings.TrimPrefix(cleanPath, "/")
		if relativePath == "" || relativePath == "." || strings.Contains(relativePath, "..") || strings.HasSuffix(relativePath, "/") {
			web.NotFoundHandler(w, r)
			return
		}
		// Static assets are file resources. Reject extension-less paths to avoid directory probing.
		if path.Ext(relativePath) == "" {
			web.NotFoundHandler(w, r)
			return
		}

		// App-owned assets (web/*.js, style.css, favicon.svg, fr-FR.json, ...)
		// change with every release, so they re-validate on each load (304 if
		// unchanged, otherwise the new file). This avoids phantom bugs like
		// "NaN j" caused by an old nodes.js left in cache.
		//
		// Vendored third-party libraries under /web/vendor/ are pinned to a
		// fixed version and only change between releases, so they get a long
		// max-age instead of re-validating on every page navigation. Before the
		// offline vendoring the CDN served these with long-lived caching; after
		// vendoring the browser re-checked ~1.4MB of AdminLTE CSS on each visit,
		// which made page transitions feel slow.
		w.Header().Set("Cache-Control", cacheControlForAsset(relativePath, staticassets.IsVersioned(r)))

		r.URL.Path = "/" + relativePath
		webStatic.ServeHTTP(w, r)
	})))
	mux.Handle("/web/node/", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebNodeHandler)))
	mux.Handle("/web/modules", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebModulesHandler)))
	mux.Handle("/web/configuration_model", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebConfigurationModelHandler)))
	mux.Handle("/web/errors", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebErrorGroupsHandler)))
	mux.Handle("/templates/properties.tmpl", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebPropertiesHandler)))
	mux.Handle("/web/users", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(WebUsersHandler))))
	mux.Handle("/web/user_edit", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(WebUserEditHandler))))
	mux.Handle("/web/user_password", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(WebUserPasswordHandler))))
	mux.Handle("POST /api/v1/users/{id}/password", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ChangeUserPasswordHandler(dbConn)))))
	mux.Handle("GET /api/v1/users", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ListUsersHandler(dbConn)))))
	mux.Handle("GET /api/v1/users/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.GetUserHandler(dbConn)))))
	mux.Handle("POST /api/v1/users", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.CreateUserHandler(dbConn)))))
	mux.Handle("PUT /api/v1/users/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.UpdateUserHandler(dbConn)))))
	mux.Handle("DELETE /api/v1/users/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.DeleteUserHandler(dbConn)))))
	mux.Handle("POST /api/v1/users/{id}/active", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SetUserActiveHandler(dbConn)))))
	// API tags agents
	mux.Handle("GET /api/v1/agents/{id}/tags", jwtAuthMiddleware(http.HandlerFunc(api.AgentTagsListHandler)))
	mux.Handle("PUT /api/v1/agents/{id}/tags", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentTagsSetHandler))))
	mux.Handle("DELETE /api/v1/agents/{id}/tags", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentTagsDeleteHandler))))
	mux.Handle("GET /api/v1/agents/{id}/audit", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentAuditListHandler))))
	mux.Handle("POST /api/v1/agents/{id}/recompile", jwtAuthMiddleware(adminOnly(api.AgentRecompileHandler(nodeStore))))
	mux.Handle("POST /api/v1/agents/{id}/rotate-certificate", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentRotateCertificateHandler))))
	mux.Handle("DELETE /api/v1/agents/{id}/rotate-certificate", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AgentRotateCertificateHandler))))
	mux.Handle("POST /api/v1/agents/{id}/restore", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.RestoreNodeHandler))))
	mux.Handle("POST /api/v1/agents/{id}/purge", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.PurgeNodeHandler))))
	// Re-registration of persistent nodes (#87)
	mux.Handle("PUT /api/v1/agents/{id}/persistent", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SetAgentPersistentHandler))))
	mux.Handle("PUT /api/v1/agents/{id}/maintenance", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SetAgentMaintenanceHandler))))
	mux.Handle("POST /api/v1/agents/{id}/approve-reregistration", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ApproveReregistrationHandler))))
	mux.Handle("POST /api/v1/agents/{id}/reregistration-window", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.SetReregistrationWindowHandler))))
	// Configuration detail (API and Web)
	mux.Handle("GET /api/v1/configuration_models/{id}/detail", jwtAuthMiddleware(http.HandlerFunc(api.GetConfigurationModelDetailHandler)))
	mux.Handle("GET /api/v1/configuration_models/{id}/diff", jwtAuthMiddleware(http.HandlerFunc(api.ConfigurationModelDiffHandler)))
	mux.Handle("POST /api/v1/configuration_models/{id}/revert", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.ConfigurationModelRevertHandler))))
	mux.Handle("GET /api/v1/configuration_models/{id}/download", jwtAuthMiddleware(http.HandlerFunc(api.DownloadConfigurationModelHandler)))
	mux.Handle("/web/configuration_model/", web.WebJWTAuthMiddleware(http.HandlerFunc(web.WebConfigurationModelDetailHandler)))
	mux.Handle("GET /api/v1/modules/{name}", jwtAuthMiddleware(http.HandlerFunc(api.GetModuleVersionHandler)))
	mux.Handle("DELETE /api/v1/agents/{id}", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.DeleteNodeHandler))))
	mux.Handle("/web/admin/audit", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(web.WebAuditHandler))))
	mux.Handle("/web/admin/notifications", web.WebJWTAuthMiddleware(middleware.WebAdminOnly(dbConn, renderDenied)(http.HandlerFunc(web.WebSecurityNotificationsHandler))))
	mux.Handle("GET /api/v1/audit", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AuditListHandler))))
	mux.Handle("GET /api/v1/audit/filters", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AuditFilterOptionsHandler))))
	mux.Handle("GET /api/v1/audit/export", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AuditExportCSVHandler))))
	mux.Handle("GET /api/v1/audit/export/json", jwtAuthMiddleware(adminOnly(http.HandlerFunc(api.AuditExportJSONHandler))))
}

// samlServeCurrent dispatches a SAML endpoint through the LIVE runtime
// middleware (auth.CurrentSamlMiddleware). When SAML is disabled at runtime the
// live middleware is nil, so the route fails closed (no SAML authentication
// path) instead of serving a stale middleware captured at startup.
func samlServeCurrent(w http.ResponseWriter, r *http.Request) {
	smw := auth.CurrentSamlMiddleware()
	if smw == nil {
		http.Redirect(w, r, "/web/login?error=deny", http.StatusFound)
		return
	}
	smw.ServeHTTP(w, r)
}

// samlRequireAccount wraps a handler with the LIVE SAML middleware's
// RequireAccount, so the account requirement (and IdP trust) is always the
// current one. When SAML is disabled the route fails closed.
func samlRequireAccount(handler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		smw := auth.CurrentSamlMiddleware()
		if smw == nil {
			http.Redirect(w, r, "/web/login?error=deny", http.StatusFound)
			return
		}
		smw.RequireAccount(handler).ServeHTTP(w, r)
	})
}
