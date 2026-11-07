package forum_test

import (
	"context"
	"strings"
	"testing"

	"sunkenstar/internal/ent"
	"sunkenstar/internal/ent/diceroll"
	"sunkenstar/internal/ent/post"
	"sunkenstar/internal/forum"
)

func TestDice(t *testing.T) {
	forEachDB(t, func(t *testing.T, s *forum.Service) {
		ctx := context.Background()
		admin, b := setup(t, s)
		alice, _ := s.Register(ctx, "alice", "alice@example.com", "password123", "")
		bob, _ := s.Register(ctx, "bob", "bob@example.com", "password123", "")

		// 固定的"随机数"：依次是 n-1、0、n-1、0……，点数就是最大、1、最大、1……
		i := 0
		s.Rand = func(n int) int {
			i++
			if i%2 == 1 {
				return n - 1
			}
			return 0
		}
		th, err := s.CreateThread(ctx, alice, b.ID, "跑团开局", "先掷先攻\n/roll 2d6+1\n/roll")
		if err != nil {
			t.Fatal(err)
		}
		op, err := s.DB().Post.Query().Where(post.ThreadID(th.ID), post.Floor(1)).Only(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			`<span class="dice-expr">2d6+1</span><span class="dice-faces"><span class="die">6</span><span class="die">1</span></span><span class="dice-mod">+1</span><span class="dice-eq">=</span><b class="dice-total">8</b>`,
			`<span class="dice-expr">1d100</span><span class="dice-faces"><span class="die">100</span></span></div>`,
		} {
			if !strings.Contains(op.BodyHTML, want) {
				t.Errorf("1 楼里没有 %s\n%s", want, op.BodyHTML)
			}
		}
		rs, err := s.DB().DiceRoll.Query().Where(diceroll.PostID(op.ID)).Order(ent.Asc(diceroll.FieldSeq)).All(ctx)
		if err != nil || len(rs) != 2 || rs[0].Expr != "2d6+1" || rs[0].Faces != "6 1" || rs[1].Expr != "1d100" || rs[1].Faces != "100" {
			t.Fatalf("存的结果不对：%v %v", rs, err)
		}

		// 真的随机：点数在范围里。
		s.Rand = nil
		p, err := s.Reply(ctx, bob, th.ID, "我也来\n/roll 20d6", 0)
		if err != nil {
			t.Fatal(err)
		}
		r, _ := s.DB().DiceRoll.Query().Where(diceroll.PostID(p.ID)).Only(ctx)
		faces := strings.Fields(r.Faces)
		if len(faces) != 20 {
			t.Fatalf("应该掷 20 个：%q", r.Faces)
		}
		for _, f := range faces {
			if len(f) != 1 || f < "1" || f > "6" {
				t.Fatalf("点数超出范围：%q", r.Faces)
			}
		}

		// 写法不对、太多：不发。引用里的 /roll 不掷。
		_, err = s.Reply(ctx, bob, th.ID, "/roll 0d6", 0)
		formErr(t, err, "body", "err.dice_expr")
		_, err = s.Reply(ctx, bob, th.ID, strings.Repeat("/roll\n", forum.MaxDicePerPost+1), 0)
		formErr(t, err, "body", "err.dice_many")
		q, err := s.Reply(ctx, bob, th.ID, "> /roll 2d6+1\n\n楼主手气不错", 0)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := s.DB().DiceRoll.Query().Where(diceroll.PostID(q.ID)).Count(ctx); n != 0 || strings.Contains(q.BodyHTML, "dice") {
			t.Fatalf("引用里的骰子不该掷：%d %s", n, q.BodyHTML)
		}

		// 编辑：骰子行以外随便改，结果不变；骰子行改、删、加都不行，版主也一样。
		op, err = s.EditPost(ctx, alice, op.ID, "跑团开局", "先掷先攻，大的先手\n/roll 2d6+1\n\n/roll")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(op.BodyHTML, `<b class="dice-total">8</b>`) || !strings.Contains(op.BodyHTML, "大的先手") {
			t.Fatalf("编辑以后结果变了：%s", op.BodyHTML)
		}
		for _, body := range []string{
			"先掷先攻\n/roll 2d6+2\n/roll",        // 改了写法
			"先掷先攻\n/roll 2d6+1",               // 删了一个
			"先掷先攻\n/roll 2d6+1\n/roll\n/roll", // 加了一个
			"先掷先攻\n/roll\n/roll 2d6+1",        // 换了顺序
		} {
			_, err = s.EditPost(ctx, alice, op.ID, "跑团开局", body)
			formErr(t, err, "body", "err.dice_edit")
			_, err = s.EditPost(ctx, admin, op.ID, "跑团开局", body)
			formErr(t, err, "body", "err.dice_edit")
		}
		_, err = s.EditPost(ctx, alice, op.ID, "跑团开局", "先掷先攻\n/roll 2d6+1\n/roll x")
		formErr(t, err, "body", "err.dice_expr")
		// 改动失败时标题也没改
		_, err = s.EditPost(ctx, alice, op.ID, "改个标题", "/roll 3d6")
		formErr(t, err, "body", "err.dice_edit")
		if th2, _ := s.Thread(ctx, th.ID); th2.Title != "跑团开局" {
			t.Fatalf("标题不该改：%s", th2.Title)
		}
		// 原来没有骰子的楼层也不能编辑出骰子
		_, err = s.EditPost(ctx, bob, q.ID, "", "/roll")
		formErr(t, err, "body", "err.dice_edit")
	})
}
