package forum

import (
	"context"
	"crypto/rand"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/diceroll"
	"sunkenstar/internal/markdown"
)

// 楼内掷骰子：正文里单独一行 /roll 2d6+3（写法见 markdown 包）。发帖、回帖时服务器掷好，结果存进 dice_rolls，
// 渲染时按顺序填进去。编辑时骰子行一个都不能加、删、改（其他地方随便改），所以点数改不了，也藏不掉。

// MaxDicePerPost 是一层楼最多几个骰子。
const MaxDicePerPost = 10

// checkDice 找出正文里的骰子，写法不对或太多时把错误写进 fe。
func checkDice(fe FormError, field, body string) []markdown.Dice {
	ds, bad := markdown.DiceLines(body)
	switch {
	case bad > 0:
		fe[field] = "err.dice_expr"
	case len(ds) > MaxDicePerPost:
		fe[field] = "err.dice_many"
	}
	return ds
}

// randN 返回 [0, n) 里的一个随机数，用 crypto/rand：掷骰子和抽楼都要谁也猜不到。
func (s *Service) randN(n int) int {
	if s.Rand != nil {
		return s.Rand(n)
	}
	v, err := rand.Int(rand.Reader, big.NewInt(int64(n)))
	if err != nil {
		panic("forum: crypto/rand: " + err.Error()) // 系统的随机数坏了，没法公平地掷
	}
	return int(v.Int64())
}

// rollDice 掷骰子。
func (s *Service) rollDice(ds []markdown.Dice) []markdown.Roll {
	if len(ds) == 0 {
		return nil
	}
	rolls := make([]markdown.Roll, len(ds))
	for i, d := range ds {
		faces := make([]int, d.N)
		for j := range faces {
			faces[j] = s.randN(d.Sides) + 1
		}
		rolls[i] = markdown.Roll{Dice: d, Faces: faces}
	}
	return rolls
}

// saveRolls 把一层楼掷出来的结果存起来。
func saveRolls(ctx context.Context, tx *ent.Tx, postID int, rolls []markdown.Roll, now time.Time) error {
	if len(rolls) == 0 {
		return nil
	}
	bulk := make([]*ent.DiceRollCreate, len(rolls))
	for i, r := range rolls {
		faces := make([]string, len(r.Faces))
		for j, f := range r.Faces {
			faces[j] = strconv.Itoa(f)
		}
		bulk[i] = tx.DiceRoll.Create().
			SetPostID(postID).SetSeq(i).SetExpr(r.Dice.String()).
			SetFaces(strings.Join(faces, " ")).SetCreatedAt(now)
	}
	return tx.DiceRoll.CreateBulk(bulk...).Exec(ctx)
}

// postRolls 读出一层楼存着的骰子结果，按顺序。
func postRolls(ctx context.Context, c *ent.Client, postID int) ([]markdown.Roll, error) {
	rs, err := c.DiceRoll.Query().Where(diceroll.PostID(postID)).Order(ent.Asc(diceroll.FieldSeq)).All(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]markdown.Roll, 0, len(rs))
	for _, r := range rs {
		d, _ := markdown.ParseDice(r.Expr)
		var faces []int
		for _, f := range strings.Fields(r.Faces) {
			n, _ := strconv.Atoi(f)
			faces = append(faces, n)
		}
		out = append(out, markdown.Roll{Dice: d, Faces: faces})
	}
	return out, nil
}

// sameDice 表示编辑后的骰子行和存着的结果一一对得上。
func sameDice(ds []markdown.Dice, rolls []markdown.Roll) bool {
	return slices.EqualFunc(ds, rolls, func(d markdown.Dice, r markdown.Roll) bool { return d == r.Dice })
}
