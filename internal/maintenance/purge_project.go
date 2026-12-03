package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"3d-vault/internal/db"
	"3d-vault/internal/drive"
)

// ProjectPurge es lo que se quita de un proyecto borrado al vaciarlo.
type ProjectPurge struct {
	ID   int64
	Name string
	// Files cuenta los archivos del proyecto que tenían alguna versión.
	Files    int
	Versions int
	// Blobs y Bytes son los contenidos que se liberan de verdad: los que no usa
	// ninguna versión de otro proyecto. Si dos proyectos que se vacían a la vez
	// comparten un contenido, cuenta en el último de la lista.
	Blobs int
	Bytes int64
	// AlreadyPurged indica que ya se había vaciado antes: no se toca.
	AlreadyPurged bool
}

// ProjectPurgeReport resume el vaciado de uno o más proyectos borrados.
type ProjectPurgeReport struct {
	Projects []ProjectPurge
	Blobs    int
	Bytes    int64
}

// FindDeletedProjects traduce lo que escribió el administrador (id o nombre
// exacto) a proyectos borrados. Rechaza uno activo, uno que no existe y un
// nombre que corresponde a varios: entonces hay que usar el id.
func FindDeletedProjects(ctx context.Context, database *db.DB, wanted []string) ([]int64, error) {
	var ids []int64
	seen := map[int64]bool{}
	err := database.ReadTx(ctx, func(tx *sql.Tx) error {
		for _, w := range wanted {
			type match struct {
				id       int64
				name     string
				archived bool
			}
			var matches []match
			rows, err := tx.QueryContext(ctx, `SELECT id, name, archived FROM projects WHERE name = ? ORDER BY id`, w)
			if err != nil {
				return fmt.Errorf("buscar proyecto: %w", err)
			}
			for rows.Next() {
				var m match
				if err := rows.Scan(&m.id, &m.name, &m.archived); err != nil {
					rows.Close()
					return err
				}
				matches = append(matches, m)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			if len(matches) == 0 {
				if id, err := strconv.ParseInt(strings.TrimSpace(w), 10, 64); err == nil {
					var m match
					err := tx.QueryRowContext(ctx, `SELECT id, name, archived FROM projects WHERE id = ?`, id).Scan(&m.id, &m.name, &m.archived)
					if err != nil && !errors.Is(err, sql.ErrNoRows) {
						return err
					}
					if err == nil {
						matches = append(matches, m)
					}
				}
			}
			// Con el mismo nombre puede haber uno activo (creado después) y el
			// borrado: vale el borrado.
			var deleted []match
			for _, m := range matches {
				if m.archived {
					deleted = append(deleted, m)
				}
			}
			switch {
			case len(matches) == 0:
				return fmt.Errorf("no hay ningún proyecto llamado exactamente «%s» ni con ese id (mayúsculas y espacios cuentan)", w)
			case len(deleted) == 0:
				return fmt.Errorf("«%s» (id %d) no está borrado: solo se vacían proyectos borrados. Bórralo antes en la web si de verdad sobra", matches[0].name, matches[0].id)
			case len(deleted) > 1:
				return fmt.Errorf("hay %d proyectos borrados llamados «%s»: indica el id", len(deleted), w)
			}
			if !seen[deleted[0].id] {
				seen[deleted[0].id] = true
				ids = append(ids, deleted[0].id)
			}
		}
		return nil
	})
	return ids, err
}

// PurgeProjects vacía proyectos borrados: quita todas las versiones de todos sus
// archivos, borrados o no, y manda a la papelera de Drive el contenido que ya no
// usa ninguna versión de ningún proyecto. Lo compartido por SHA-256 con otro
// proyecto se queda. No toca versiones ni archivos de otros proyectos, así que no
// recorta el historial de los activos como bajar --older-than en Purge.
//
// Quedan las filas del proyecto y de sus archivos, para que la actividad y los
// eventos sigan apuntando a algo; el proyecto queda marcado (purged_at) y ya no
// se puede recuperar. Su nombre se libera para un proyecto nuevo.
//
// Como Purge: el servidor debe estar detenido, primero se borran las filas y
// después se manda a la papelera, y sin apply se deshace la transacción, así
// que la simulación coincide con lo real. Rechaza un proyecto que no esté borrado.
func PurgeProjects(ctx context.Context, database *db.DB, drv *drive.Client, ids []int64, apply bool, now time.Time) (ProjectPurgeReport, error) {
	var (
		report ProjectPurgeReport
		trash  []string
	)
	err := database.WriteTx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			var (
				p        = ProjectPurge{ID: id}
				archived bool
				purgedAt sql.NullInt64
			)
			err := tx.QueryRowContext(ctx, `SELECT name, archived, purged_at FROM projects WHERE id = ?`, id).Scan(&p.Name, &archived, &purgedAt)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("no existe el proyecto %d", id)
			}
			if err != nil {
				return fmt.Errorf("leer proyecto: %w", err)
			}
			if !archived {
				return fmt.Errorf("«%s» (id %d) no está borrado: solo se vacían proyectos borrados", p.Name, id)
			}
			if purgedAt.Valid {
				p.AlreadyPurged = true
				report.Projects = append(report.Projects, p)
				continue
			}

			if _, err := tx.ExecContext(ctx, `
				CREATE TEMP TABLE purge_versions AS
				SELECT v.id, v.asset_id FROM versions v JOIN assets a ON a.id = v.asset_id WHERE a.project_id = ?`, id); err != nil {
				return fmt.Errorf("elegir versiones: %w", err)
			}
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(DISTINCT asset_id) FROM purge_versions`).Scan(&p.Versions, &p.Files); err != nil {
				return fmt.Errorf("contar versiones: %w", err)
			}
			// Un bloqueo de un archivo sin versiones no protege nada.
			if _, err := tx.ExecContext(ctx, `DELETE FROM locks WHERE asset_id IN (SELECT id FROM assets WHERE project_id = ?)`, id); err != nil {
				return fmt.Errorf("quitar bloqueos: %w", err)
			}
			freed, blobs, bytes, err := deleteVersions(ctx, tx)
			if err != nil {
				return err
			}
			trash = append(trash, freed...)
			p.Blobs, p.Bytes = blobs, bytes
			report.Blobs += blobs
			report.Bytes += bytes
			// El nombre queda libre para un proyecto nuevo: name_key es único.
			if _, err := tx.ExecContext(ctx, `UPDATE projects SET purged_at = ?, name_key = name_key || ' #vaciado-' || id WHERE id = ?`,
				now.UnixMilli(), id); err != nil {
				return fmt.Errorf("marcar proyecto: %w", err)
			}
			report.Projects = append(report.Projects, p)
		}
		if !apply {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		return report, nil
	}
	if err != nil {
		return ProjectPurgeReport{}, err
	}
	return report, trashAll(ctx, drv, trash)
}
