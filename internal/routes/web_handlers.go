package routes

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/openinfraops/powershell-dsc-pullserver/internal/web"
)

// WebLoginHandler serves the login page
func WebLoginHandler(w http.ResponseWriter, r *http.Request) {
	f, err := web.TemplatesFS().Open("login.tmpl")
	if err != nil {
		slog.Error("web login: open template", "error", err)
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		slog.Error("web login: read template", "error", err)
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, "login.tmpl", time.Time{}, bytes.NewReader(data))
}

// WebUsersHandler serves the users page
func WebUsersHandler(w http.ResponseWriter, r *http.Request) {
	web.RenderPage(w, r, "users.tmpl", "Users")
}

// WebUserEditHandler serves the user edit page
func WebUserEditHandler(w http.ResponseWriter, r *http.Request) {
	web.RenderPage(w, r, "user_edit.tmpl", "Edit User")
}

// WebUserPasswordHandler serves the user password page
func WebUserPasswordHandler(w http.ResponseWriter, r *http.Request) {
	web.RenderPage(w, r, "user_password.tmpl", "User Password")
}
