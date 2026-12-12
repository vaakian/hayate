package engine

import "github.com/anacrolix/torrent"

// sequentialWindow is how many pieces ahead a torrent downloading in
// order asks for first.
const sequentialWindow = 48

// sequential raises the next pieces still wanted, in order, so the file
// fills from the start and plays while it comes. The rest still download
// at normal priority, so slow pieces don't hold everything up.
func sequential(t *torrent.Torrent) {
	if t.Info() == nil {
		return
	}
	n, raised := t.NumPieces(), 0
	for i := 0; i < n && raised < sequentialWindow; i++ {
		ps := t.PieceState(i)
		if ps.Complete || ps.Priority == torrent.PiecePriorityNone {
			continue
		}
		prio := torrent.PiecePriorityHigh
		if raised < 4 {
			prio = torrent.PiecePriorityNow
		}
		if ps.Priority < prio {
			t.Piece(i).SetPriority(prio)
		}
		raised++
	}
}
