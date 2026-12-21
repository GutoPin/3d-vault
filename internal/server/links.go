package server

import (
	"net/http"
	"path"
	"strings"

	"3d-vault/internal/blendrefs"
	"3d-vault/internal/vault"
)

// linkKind es el nombre de un tipo de enlace para la web.
func linkKind(kind string) string {
	switch kind {
	case blendrefs.KindLibrary:
		return "Archivo enlazado"
	case blendrefs.KindImage:
		return "Textura"
	case blendrefs.KindSound:
		return "Sonido"
	case blendrefs.KindMovie:
		return "Video"
	case blendrefs.KindFont:
		return "Fuente"
	case blendrefs.KindVolume:
		return "Volumen"
	case blendrefs.KindCache:
		return "Caché"
	}
	return kind
}

// webLinkedZip entrega un .blend con todo lo que usa y está en 3D-Vault, con
// las carpetas de la carpeta de 3D-Vault de una PC («Proyecto/carpeta/…»): así
// las rutas relativas funcionan al descomprimirlo, también entre proyectos.
func (s *Server) webLinkedZip(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	files, err := s.svc.LinkedClosure(r.Context(), id)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	hidden, err := s.hiddenProjects(r)
	if err != nil {
		s.webFail(w, r, err)
		return
	}
	// Lo enlazado desde carpetas privadas que no ve no va en el ZIP.
	kept := files[:0]
	for _, f := range files {
		if !hidden[f.Asset.ProjectID] {
			kept = append(kept, f)
		}
	}
	files = kept
	entries := make([]zipEntry, len(files))
	for i, f := range files {
		entries[i] = zipEntry{name: f.Folder + "/" + f.Asset.Path, versionID: f.Asset.HeadVersionID, size: f.Asset.SizeBytes}
	}
	name := strings.TrimSuffix(path.Base(files[0].Asset.Path), path.Ext(files[0].Asset.Path))
	s.writeZip(w, r, name+" con enlaces.zip", entries)
}

// apiLinks devuelve lo que usa un archivo y quién lo usa.
func (s *Server) apiLinks(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	links, err := s.visibleLinks(r, id)
	if err != nil {
		s.writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, links)
}

// visibleLinks es AssetLinks sin nombrar archivos de carpetas privadas que quien
// pide no ve: el enlace sigue, sin decir a qué archivo apunta.
func (s *Server) visibleLinks(r *http.Request, id int64) (vault.AssetLinks, error) {
	links, err := s.svc.AssetLinks(r.Context(), id)
	if err != nil {
		return links, err
	}
	hidden, err := s.hiddenProjects(r)
	if err != nil || len(hidden) == 0 {
		return links, err
	}
	// Un enlace a una carpeta privada que no ve sale como faltante: ni a qué
	// archivo apunta ni si existe.
	for i, l := range links.Uses {
		if l.Project != nil && hidden[l.Project.ID] {
			links.Uses[i] = vault.Link{Kind: l.Kind, Raw: l.Raw, Pattern: l.Pattern, Status: vault.LinkMissing}
		}
	}
	users := links.UsedBy[:0]
	for _, u := range links.UsedBy {
		if !hidden[u.Project.ID] {
			users = append(users, u)
		}
	}
	links.UsedBy = users
	return links, nil
}
