package drive

import "testing"

// SetPieceSize cambia el tamaño de pieza durante una prueba.
func SetPieceSize(t *testing.T, n int64) {
	old := pieceSize
	pieceSize = n
	t.Cleanup(func() { pieceSize = old })
}
