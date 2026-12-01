package vault

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// DiskSpace devuelve el espacio libre y el total de la cuenta de Drive. Una
// cuenta sin límite da error: no hay nada que avisar.
func (s *Service) DiskSpace(ctx context.Context) (free, total int64, err error) {
	q, err := s.drive.Quota(ctx)
	if err != nil {
		return 0, 0, err
	}
	if q.Limit == 0 {
		return 0, 0, errors.New("la cuenta de Drive no tiene límite")
	}
	return q.Limit - q.Usage, q.Limit, nil
}

// ListLockedAssets devuelve los archivos bloqueados de todos los proyectos, del
// bloqueo más viejo al más nuevo.
func (s *Service) ListLockedAssets(ctx context.Context) ([]Asset, error) {
	var assets []Asset
	err := s.db.ReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+assetColumns+assetFrom+` AND l.asset_id IS NOT NULL ORDER BY l.locked_at, a.id`)
		if err != nil {
			return fmt.Errorf("listar bloqueos: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			a, err := scanAsset(rows)
			if err != nil {
				return fmt.Errorf("leer archivo: %w", err)
			}
			assets = append(assets, a)
		}
		return rows.Err()
	})
	return assets, err
}
