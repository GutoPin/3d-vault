package maintenance

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"3d-vault/internal/db"
	"3d-vault/internal/drive"
)

// errDryRun deshace la transacción de una simulación.
var errDryRun = errors.New("simulación")

// PurgeReport resume una purga.
type PurgeReport struct {
	Versions int
	// Files son los archivos borrados que pierden todas sus versiones.
	Files int
	// Blobs y Bytes son los contenidos que ya no usa ninguna versión y lo que
	// ocupan. Van a la papelera de Drive, donde duran 30 días.
	Blobs int
	Bytes int64
}

// Purge borra las versiones anteriores a cutoff, salvo la actual de cada archivo
// y las keepLast más nuevas. A los archivos borrados antes de cutoff les quita
// todas las versiones; su fila queda para que la actividad y los eventos sigan
// apuntando a algo. Un contenido solo se quita cuando ninguna versión lo usa, lo
// que protege a las restauradas, que comparten el de su origen.
//
// Borra primero las filas y después manda los archivos a la papelera de Drive:
// si se corta a medias, quedan archivos sin registrar, inofensivos, que check
// cuenta. Al revés quedarían filas sin datos. Sin apply hace lo mismo en la base
// y deshace la transacción, así que la simulación coincide con la purga real. El
// servidor debe estar detenido.
func Purge(ctx context.Context, database *db.DB, drv *drive.Client, keepLast int, cutoff time.Time, apply bool) (PurgeReport, error) {
	var (
		report PurgeReport
		trash  []string
	)
	before := cutoff.UnixMilli()
	err := database.WriteTx(ctx, func(tx *sql.Tx) error {
		// Se fija la lista antes de borrar: al borrar cambia el orden de las que quedan.
		if _, err := tx.ExecContext(ctx, `
			CREATE TEMP TABLE purge_versions AS
			SELECT id, asset_id FROM (
				SELECT v.id, v.asset_id, v.number, v.created_at, a.head_version, a.deleted_at,
					ROW_NUMBER() OVER (PARTITION BY v.asset_id ORDER BY v.number DESC) AS newest
				FROM versions v JOIN assets a ON a.id = v.asset_id)
			WHERE deleted_at < ? OR (number <> head_version AND newest > ? AND created_at < ?)`,
			before, keepLast, before); err != nil {
			return fmt.Errorf("elegir versiones: %w", err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM purge_versions`).Scan(&report.Versions); err != nil {
			return fmt.Errorf("contar versiones: %w", err)
		}
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM assets WHERE deleted_at < ? AND id IN (SELECT asset_id FROM purge_versions)`,
			before).Scan(&report.Files); err != nil {
			return fmt.Errorf("contar archivos: %w", err)
		}

		ids, blobs, bytes, err := deleteVersions(ctx, tx)
		if err != nil {
			return err
		}
		trash = ids
		report.Blobs, report.Bytes = blobs, bytes
		if !apply {
			return errDryRun
		}
		return nil
	})
	if errors.Is(err, errDryRun) {
		return report, nil
	}
	if err != nil {
		return PurgeReport{}, err
	}
	return report, trashAll(ctx, drv, trash)
}

// deleteVersions borra las versiones de temp.purge_versions y después los
// contenidos que ya no usa ninguna versión de ningún proyecto. Devuelve los
// archivos de Drive que hay que mandar a la papelera, cuántos son y cuánto ocupan.
func deleteVersions(ctx context.Context, tx *sql.Tx) (trash []string, blobs int, bytes int64, err error) {
	for _, stmt := range []string{
		`UPDATE activity SET version_id = NULL WHERE version_id IN (SELECT id FROM purge_versions)`,
		// restored_from de las versiones que quedan pasa a NULL por la clave foránea.
		`DELETE FROM versions WHERE id IN (SELECT id FROM purge_versions)`,
		// Los enlaces leídos de un contenido que ya no tiene ninguna versión.
		`DELETE FROM blend_refs WHERE file_sha256 NOT IN (SELECT file_sha256 FROM versions)`,
		`DELETE FROM blend_scans WHERE file_sha256 NOT IN (SELECT file_sha256 FROM versions)`,
		`DROP TABLE temp.purge_versions`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return nil, 0, 0, fmt.Errorf("purgar versiones: %w", err)
		}
	}

	rows, err := tx.QueryContext(ctx, `SELECT drive_file_id, size FROM blobs WHERE sha256 NOT IN (SELECT file_sha256 FROM versions)`)
	if err != nil {
		return nil, 0, 0, fmt.Errorf("elegir contenidos: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id   string
			size int64
		)
		if err := rows.Scan(&id, &size); err != nil {
			return nil, 0, 0, fmt.Errorf("leer contenido: %w", err)
		}
		trash = append(trash, id)
		blobs++
		bytes += size
	}
	if err := rows.Err(); err != nil {
		return nil, 0, 0, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM blobs WHERE sha256 NOT IN (SELECT file_sha256 FROM versions)`); err != nil {
		return nil, 0, 0, fmt.Errorf("purgar contenidos: %w", err)
	}
	return trash, blobs, bytes, nil
}

// trashAll manda a la papelera de Drive los contenidos ya quitados de la base.
func trashAll(ctx context.Context, drv *drive.Client, trash []string) error {
	var errs []error
	for _, id := range trash {
		if err := drv.Trash(ctx, id); err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%d archivos no se pudieron mandar a la papelera de Drive; quedan sin uso y check los cuenta: %w", len(errs), errors.Join(errs...))
	}
	return nil
}
