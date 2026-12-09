package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Tutanka01/MicroServices-Course/file-service/internal/domain"
)

// GetAny returns a file whatever its status. Tests only: production reads go
// through Get, which hides every file that is not AVAILABLE.
func (s *Store) GetAny(ctx context.Context, companyID, fileID string) (domain.File, bool, error) {
	f, err := scanFile(s.db.QueryRowContext(ctx, `SELECT `+fileColumns+` FROM files
		WHERE id = ? AND company_id = ?`, fileID, companyID))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.File{}, false, nil
	}
	return f, err == nil, err
}
