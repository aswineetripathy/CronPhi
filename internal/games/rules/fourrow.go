package rules

import (
	"encoding/json"
	"math/rand/v2"
)

// Four in a Row (PRD 4.2): 7 columns, 6 rows, two players; four in a line wins; a full board with
// no line is a draw.

const (
	FourRowID = "four_in_a_row"
	frCols    = 7
	frRows    = 6
)

// frDefaultOrder: the open column nearest the centre (PRD section 4, default move).
var frDefaultOrder = [frCols]int{3, 2, 4, 1, 5, 0, 6}

type FourRow struct{}

func (FourRow) ID() string      { return FourRowID }
func (FourRow) Title() string   { return "Four in a Row" }
func (FourRow) MinPlayers() int { return 2 }
func (FourRow) MaxPlayers() int { return 2 }

func (FourRow) New(players int, rnd *rand.Rand) State {
	s := &FourRowState{turn: rnd.IntN(2), result: Result{Winner: -1}, active: [2]bool{true, true}}
	for c := range s.board {
		for r := range s.board[c] {
			s.board[c][r] = -1
		}
	}
	return s
}

type FourRowState struct {
	board  [frCols][frRows]int // [column][row], row 0 at the bottom; -1 empty, else the seat
	turn   int
	active [2]bool
	result Result
	last   *FourRowMove
	line   [][2]int // the winning four, for highlighting
}

type FourRowMove struct {
	Seat   int  `json:"seat"`
	Column int  `json:"column"`
	Row    int  `json:"row"`
	Auto   bool `json:"auto"`
}

type FourRowView struct {
	Board [][]int      `json:"board"` // [column][row], row 0 at the bottom
	Last  *FourRowMove `json:"last"`
	Line  [][2]int     `json:"line"`
	Open  []int        `json:"open"` // columns that aren't full
}

func (s *FourRowState) Turn() int {
	if s.result.Finished {
		return -1
	}
	return s.turn
}

func (s *FourRowState) Result() Result { return s.result }

func (s *FourRowState) Act(seat int, action json.RawMessage) error {
	if s.result.Finished {
		return errFinished()
	}
	if seat != s.turn {
		return errNotYourTurn()
	}
	var a struct {
		Column *int `json:"column"`
	}
	if err := json.Unmarshal(action, &a); err != nil || a.Column == nil {
		return illegal("Choose a column")
	}
	c := *a.Column
	if c < 0 || c >= frCols {
		return illegal("Choose a column")
	}
	if s.height(c) == frRows {
		return illegal("That column is full")
	}
	s.drop(seat, c, false)
	return nil
}

func (s *FourRowState) Default(seat int) {
	if s.result.Finished || seat != s.turn {
		return
	}
	for _, c := range frDefaultOrder {
		if s.height(c) < frRows {
			s.drop(seat, c, true)
			return
		}
	}
}

func (s *FourRowState) Remove(seat int) {
	if seat < 0 || seat > 1 || !s.active[seat] {
		return
	}
	s.active[seat] = false
	if !s.result.Finished {
		s.result = Result{Finished: true, Winner: 1 - seat}
	}
}

func (s *FourRowState) height(c int) int {
	n := 0
	for n < frRows && s.board[c][n] != -1 {
		n++
	}
	return n
}

func (s *FourRowState) drop(seat, c int, auto bool) {
	r := s.height(c)
	s.board[c][r] = seat
	s.last = &FourRowMove{Seat: seat, Column: c, Row: r, Auto: auto}
	if line := s.lineThrough(c, r); line != nil {
		s.line = line
		s.result = Result{Finished: true, Winner: seat}
		return
	}
	full := true
	for col := range frCols {
		if s.height(col) < frRows {
			full = false
			break
		}
	}
	if full {
		s.result = Result{Finished: true, Winner: -1, Draw: true}
		return
	}
	s.turn = 1 - s.turn
}

// lineThrough returns four in a row through (c, r) for the disc there, or nil.
func (s *FourRowState) lineThrough(c, r int) [][2]int {
	who := s.board[c][r]
	for _, d := range [][2]int{{1, 0}, {0, 1}, {1, 1}, {1, -1}} {
		cells := [][2]int{{c, r}}
		for _, sign := range []int{1, -1} {
			for k := 1; k < 4; k++ {
				x, y := c+sign*k*d[0], r+sign*k*d[1]
				if x < 0 || x >= frCols || y < 0 || y >= frRows || s.board[x][y] != who {
					break
				}
				cells = append(cells, [2]int{x, y})
			}
		}
		if len(cells) >= 4 {
			return cells
		}
	}
	return nil
}

func (s *FourRowState) View(int) any {
	v := FourRowView{Board: make([][]int, frCols), Last: s.last, Line: s.line, Open: []int{}}
	if v.Line == nil {
		v.Line = [][2]int{}
	}
	for c := range frCols {
		v.Board[c] = append([]int(nil), s.board[c][:]...)
		if s.height(c) < frRows {
			v.Open = append(v.Open, c)
		}
	}
	return v
}
