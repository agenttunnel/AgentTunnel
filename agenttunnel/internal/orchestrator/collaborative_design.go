package orchestrator

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/agenttunnel/agenttunnel-go/internal/contracts"
	"github.com/agenttunnel/agenttunnel-go/internal/providers"
)

const (
	// maxDesignRounds bounds a collaborative design debate: one round of
	// independent proposals, then discussion until the panel converges or
	// the rounds run out.
	maxDesignRounds = 3
)

// designSeat is one designer's place at the table: the runtime it speaks
// from and the proposal it currently stands behind. A seat that failed its
// latest round keeps its previous proposal, marked stale.
type designSeat struct {
	Name    string
	Runtime string
	rt      contracts.LeadRuntime
	text    string
	spoke   int
	failed  int
	// err is why the seat last failed, for the loss note. Only a seat that
	// never produced text counts as lost; one that spoke and later failed
	// keeps its text, marked stale.
	err string
}

// collaborativeDesignRound runs one pass of a collaborative design turn. Each
// elected designer proposes a full design independently; in the rounds that
// follow every designer sees every peer proposal by name and must engage with
// them — name who it agrees and disagrees with, concede what a peer got
// right, revise or defend its own design — ending with a CONSENSUS line. The
// debate stops early once at least two designers replied fresh in a round,
// every fresh reply said yes, and at least half the panel said yes most
// recently. A facilitator on the first seat's runtime then synthesizes the
// one agreed design; the discussion consensus is the panel saying the
// emerging draft is signable, the facilitator is what writes it. It returns
// the agreed design and, when the panel lost designers along the way, a note
// that says so.
func (o *Orchestrator) collaborativeDesignRound(ctx context.Context, threadID contracts.ThreadID, anchor contracts.AgentID, in designInput, seats []contracts.LeadRuntime, images []providers.ImageInput) (string, string, error) {
	panel := make([]designSeat, len(seats))
	for i, rt := range seats {
		panel[i] = designSeat{
			Name:    fmt.Sprintf("designer-%d", i+1),
			Runtime: runtimeLabel(rt),
			rt:      rt,
		}
	}

	// proposals is what the table sees: a seat that failed a round keeps its
	// earlier proposal, marked stale.
	proposals := make(map[string]string, len(panel))
	var agreed map[string]bool
	// converged reports whether the panel can stop early: at least two seats
	// replied fresh this round, every fresh reply said yes, and at least half
	// the panel said yes most recently. A seat that spoke and then went quiet
	// keeps its last vote, so a stale seat is not dissent; a fresh "no" always
	// keeps the debate going.
	converged := func(fresh map[string]bool, freshYes int) bool {
		if freshYes < 2 || freshYes != len(fresh) {
			return false
		}
		yes := 0
		for _, s := range panel {
			if agreed[s.Name] {
				yes++
			}
		}
		return 2*yes >= len(panel)
	}
	for round := 1; round <= maxDesignRounds && ctx.Err() == nil; round++ {
		texts := make([]string, len(panel))
		fails := make([]string, len(panel))
		tasks := make([]contracts.DispatchTask, len(panel))
		for i, seat := range panel {
			name := fmt.Sprintf("%s-r%d", seat.Name, round)
			tasks[i] = contracts.DispatchTask{
				AgentID:       contracts.AgentID(fmt.Sprintf("agent-%s-r%d", seat.Name, round)),
				ParentAgentID: anchor,
				Name:          name,
				Role:          contracts.RoleDesigner,
				Task:          in.Request,
				Harness:       seat.rt.Harness,
				Model:         seat.rt.Model,
			}
		}
		if err := o.runner.Dispatch(ctx, threadID, tasks); err != nil {
			return "", "", err
		}

		// Each designer is its own one-shot session on its elected runtime,
		// run in parallel like a plan panel. Round 1 is independent by
		// design; later rounds see every peer proposal. Every round sees the
		// turn's images, as a plan panel's merge does: a later round may have
		// to check a claim against the sketch.
		var wg sync.WaitGroup
		sem := make(chan struct{}, o.runner.concurrency())
		for i := range panel {
			wg.Add(1)
			sem <- struct{}{}
			go func() {
				defer wg.Done()
				defer func() { <-sem }()
				var prompt string
				if round == 1 {
					lens := planLenses[i%len(planLenses)]
					prompt = buildDesignPrompt(designInput{
						History:  in.History,
						Request:  in.Request,
						Steering: in.Steering,
						Current:  in.Current,
						Lens:     fmt.Sprintf("You are one of %d designers proposing independently from the same request; none of you sees the others' proposals yet, and the panel debates them afterwards. Do not hedge to be agreeable: commit to the design you believe in. %s", len(panel), lens),
					}) + o.imagesFor(panel[i].rt.Harness, images)
				} else {
					prompt = buildDesignDiscussionPrompt(in, panel, proposals, i, round) + o.imagesFor(panel[i].rt.Harness, images)
				}
				texts[i], fails[i] = o.runDraftAgent(ctx, threadID, tasks[i], panel[i].rt, contracts.RoleDesigner, "design", prompt, images)
			}()
		}
		wg.Wait()
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}

		fresh := map[string]bool{}
		freshYes := 0
		for i := range panel {
			seat := &panel[i]
			if fails[i] != "" {
				seat.failed, seat.err = round, fails[i]
			} else {
				clean, yes := parseDesignConsensus(texts[i])
				switch {
				case clean != "":
					seat.text, seat.spoke, seat.failed, seat.err = clean, round, 0, ""
				case seat.text == "":
					// A bare consensus marker with no design behind it is not
					// a proposal: the seat failed this round.
					seat.failed, seat.err = round, "reply carried no design"
				default:
					// The seat already has a proposal: a bare marker is still
					// its vote, and the proposal it keeps is now stale.
					seat.failed, seat.err = round, "reply carried no design; kept its earlier proposal"
				}
				if clean != "" || seat.text != "" {
					if agreed == nil {
						agreed = map[string]bool{}
					}
					fresh[seat.Name] = true
					agreed[seat.Name] = yes
					if yes {
						freshYes++
					}
				}
			}
			if seat.text == "" {
				continue
			}
			proposals[seat.Name] = seat.text
			if seat.failed > 0 {
				proposals[seat.Name] = fmt.Sprintf("(stale: from round %d; this designer failed in round %d) %s", seat.spoke, seat.failed, seat.text)
			}
		}

		if round == 1 {
			lost := lostDesigners(panel)
			if len(lost) == len(panel) {
				return "", "", fmt.Errorf("no designer returned a design: %s", strings.Join(lost, "; "))
			}
		}

		// Publish the round so the debate is observable as it happens.
		var sb strings.Builder
		for i := range panel {
			if pos := proposals[panel[i].Name]; pos != "" {
				fmt.Fprintf(&sb, "### %s (%s)\n\n%s\n\n", panel[i].Name, panel[i].Runtime, pos)
			}
		}
		if sb.Len() > 0 {
			o.runner.setSharedContext(ctx, threadID, fmt.Sprintf("design_proposals_round_%d", round), sb.String(), "")
		}

		if round == 1 {
			var survivors []designSeat
			for _, seat := range panel {
				if seat.text != "" {
					survivors = append(survivors, seat)
				}
			}
			if len(survivors) == 1 {
				return survivors[0].text, lostDesignersNote(len(survivors), len(panel), lostDesigners(panel)), nil
			}
		}
		if round > 1 {
			if len(fresh) == 0 || converged(fresh, freshYes) {
				break
			}
		}
	}
	if ctx.Err() != nil {
		return "", "", ctx.Err()
	}

	var ok []designSeat
	for i := range panel {
		if panel[i].text != "" {
			ok = append(ok, panel[i])
		}
	}
	if len(ok) == 0 {
		lost := lostDesigners(panel)
		if len(lost) == 0 {
			for i := range panel {
				lost = append(lost, fmt.Sprintf("%s (%s): no design returned", panel[i].Name, panel[i].Runtime))
			}
		}
		return "", "", fmt.Errorf("no designer returned a design: %s", strings.Join(lost, "; "))
	}

	// The facilitator on the first seat's runtime synthesizes the one agreed
	// design. It has read the whole debate and picks the strongest design the
	// panel supports rather than averaging them.
	facilitator := contracts.DispatchTask{
		AgentID:       "agent-design-facilitator",
		ParentAgentID: anchor,
		Name:          "design-facilitator",
		Role:          contracts.RoleFacilitator,
		Task:          "Synthesize the designers' agreed design",
		Harness:       panel[0].rt.Harness,
		Model:         panel[0].rt.Model,
	}
	if err := o.runner.Dispatch(ctx, threadID, []contracts.DispatchTask{facilitator}); err != nil {
		return "", "", err
	}
	design, fail := o.runDraftAgent(ctx, threadID, facilitator, panel[0].rt, contracts.RoleFacilitator, "design", buildDesignFacilitatorPrompt(in, panel, proposals)+o.imagesFor(panel[0].rt.Harness, images), images)
	if fail != "" {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", fmt.Errorf("synthesizing the agreed design: %s (the proposals are in shared context as design_proposals_round_*)", fail)
	}
	return design, lostDesignersNote(len(ok), len(panel), lostDesigners(panel)), nil
}

// lostDesigners names the seats that never produced a design, with the last
// error that stopped each. A seat that spoke and later failed keeps its text,
// marked stale, so it is not lost.
func lostDesigners(panel []designSeat) []string {
	var lost []string
	for i := range panel {
		if panel[i].text != "" {
			continue
		}
		reason := panel[i].err
		if reason == "" {
			reason = "no design returned"
		}
		lost = append(lost, fmt.Sprintf("%s (%s): %s", panel[i].Name, panel[i].Runtime, reason))
	}
	return lost
}

// lostDesignersNote reports a panel that quietly came from fewer designers
// than were seated, in the plan panel's wording.
func lostDesignersNote(ok, total int, lost []string) string {
	if len(lost) == 0 {
		return ""
	}
	return fmt.Sprintf("\n\n> %d of %d designers returned a design; lost: %s.", ok, total, strings.Join(lost, "; "))
}

// parseDesignConsensus reads a discussion reply's final line: it must say
// "CONSENSUS: yes" or "CONSENSUS: no" (case-insensitive). A trailing period is
// tolerated, so "CONSENSUS: yes." counts as yes. The line is stripped from the
// stored proposal, and agreed reports a yes. A reply without one is a no that
// keeps its text.
func parseDesignConsensus(text string) (clean string, agreed bool) {
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if len(line) >= len("CONSENSUS:") && strings.EqualFold(line[:len("CONSENSUS:")], "CONSENSUS:") {
			value := strings.TrimRight(strings.TrimSpace(line[len("CONSENSUS:"):]), ". \t")
			clean = strings.TrimSpace(strings.Join(lines[:i], "\n"))
			return clean, strings.EqualFold(value, "yes")
		}
		return text, false
	}
	return text, false
}

// buildDesignDiscussionPrompt assembles one designer's prompt for a debate
// round: it sees every designer's current proposal by name — its own marked —
// and must engage with them by name.
func buildDesignDiscussionPrompt(in designInput, panel []designSeat, proposals map[string]string, self, round int) string {
	var b strings.Builder
	b.WriteString(designHeader)
	if strings.TrimSpace(in.History) != "" {
		b.WriteString("\n\n## Conversation so far\n")
		b.WriteString(in.History)
	}
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n## Current design\n")
		b.WriteString(in.Current)
		b.WriteString("\n\nThe request below changes this design. Revise it; do not start over unless the request overturns it.")
	}
	b.WriteString("\n\n## Request\n")
	b.WriteString(in.Request)
	if len(in.Steering) > 0 {
		b.WriteString("\n\n")
		b.WriteString(soloSteeringSection(in.Steering))
	}
	fmt.Fprintf(&b, "\n\n## Designers' proposals\n\nYou are %s (%s). The other designers proposed:\n", panel[self].Name, panel[self].Runtime)
	for i := range panel {
		pos := proposals[panel[i].Name]
		if pos == "" {
			continue
		}
		label := fmt.Sprintf("%s (%s)", panel[i].Name, panel[i].Runtime)
		if i == self {
			label += " — you"
		}
		fmt.Fprintf(&b, "\n### %s\n%s\n", label, pos)
	}
	fmt.Fprintf(&b, "\nThis is round %d of the discussion. State your revised position and engage with your peers by name: say where you agree with each designer and where you disagree and why, concede where a peer is right, and revise or defend your own design. Answer the designers, do not just restate yourself.\n", round)
	b.WriteString("\nWrite markdown text; redraw a diagram only where your revision changes it.\n")
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n")
		b.WriteString(designRevisionFormat)
		b.WriteString("\n")
	}
	b.WriteString("\nEnd your reply with exactly one final line:\nCONSENSUS: yes\n\nwhere yes means \"I can sign the emerging consensus draft\" — the panel is converging on a design you can stand behind — or CONSENSUS: no when you cannot yet. The line must be the last thing you write.")
	return b.String()
}

// buildDesignFacilitatorPrompt assembles the synthesis prompt: the panel's
// final proposals, the rules for reconciling them, and the design format.
func buildDesignFacilitatorPrompt(in designInput, panel []designSeat, proposals map[string]string) string {
	var b strings.Builder
	b.WriteString(designHeader)
	b.WriteString("\n\nYou are the facilitator. Designers proposed designs independently, then debated them by name. Synthesize the one agreed design the user will read.")
	if strings.TrimSpace(in.History) != "" {
		b.WriteString("\n\n## Conversation so far\n")
		b.WriteString(in.History)
	}
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n## Current design\n")
		b.WriteString(in.Current)
		b.WriteString("\n\nThe request below changes this design. Revise it; do not start over unless the request overturns it.")
	}
	b.WriteString("\n\n## Request\n")
	b.WriteString(in.Request)
	if len(in.Steering) > 0 {
		b.WriteString("\n\n")
		b.WriteString(soloSteeringSection(in.Steering))
	}
	b.WriteString("\n\n## Designers' final proposals\n")
	for i := range panel {
		if pos := proposals[panel[i].Name]; pos != "" {
			fmt.Fprintf(&b, "\n### %s (%s)\n%s\n", panel[i].Name, panel[i].Runtime, pos)
		}
	}
	b.WriteString(`
## How to synthesize
- Keep what the designers converged on: agreement after debate is the strongest signal you have.
- Where they still disagree, choose the better-grounded option and say why in a line. Do not average two designs into a third that no designer proposed.
- Keep any risk or open question one designer raised unless another shows it does not apply.
- Check disputed claims against the repository before you rely on either side.

`)
	b.WriteString(designFormat)
	b.WriteString("\n\nThe agreed design has one more short section, right after the opening sentence: \"## Where the designers differed\". For each disagreement resolved above, give the options, who held each, and what you chose and why. Write \"The designers agreed.\" when they did.")
	if strings.TrimSpace(in.Current) != "" {
		b.WriteString("\n\n")
		b.WriteString(designRevisionFormat)
	}
	return b.String()
}
