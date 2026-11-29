package team

import (
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"hobstack/internal/config"
	"hobstack/internal/mcp"
	"hobstack/internal/prompt"
	"hobstack/internal/runner"
	"hobstack/internal/store"
)

// maxQuestions: how many questions an agent can ask in a round.
const maxQuestions = 2

// brainstormRun starts the brainstorming run for the card: builds the turn from the topic,
// sets the card to running and starts the run (read-only, separate session). Called with t.work held.
func (t *Team) brainstormRun(p store.Project, a store.Agent, agents []store.Agent, card store.BrainstormCard) error {
	turn, err := t.brainstormTurn(p, a, agents, card)
	if err == nil {
		err = t.startRunOpts(p, a, agents, runOpts{Turn: turn, Card: &card})
	}
	if err != nil {
		// the run did not start: the card stays failed (with Retry), it is not retried endlessly
		if serr := t.st.SetCardState(card.ID, store.CardFailed, "", err.Error()); serr != nil {
			log.Printf("brainstorm card %d: %v", card.ID, serr)
		}
		t.emit(p.ID, "brainstorm", map[string]int64{"topicId": card.TopicID})
	}
	return err
}

// brainstormTurn writes the agent's turn for the card, with what it may see of the topic.
func (t *Team) brainstormTurn(p store.Project, a store.Agent, agents []store.Agent, card store.BrainstormCard) (string, error) {
	topic, err := t.st.GetTopic(card.TopicID)
	if err != nil {
		return "", err
	}
	rounds, err := t.st.TopicRounds(topic.ID)
	if err != nil {
		return "", err
	}
	cards, err := t.st.TopicCards(topic.ID)
	if err != nil {
		return "", err
	}
	files, err := t.st.ListTopicFiles(topic.ID)
	if err != nil {
		return "", err
	}
	asked, err := t.st.QuestionsAsked(card.RoundID, a.ID)
	if err != nil {
		return "", err
	}

	names := map[int64]string{}
	for _, ag := range agents {
		names[ag.ID] = ag.Name
	}
	if card.Combined() {
		return t.combineTurn(topic, files, cards, names, card), nil
	}
	c := prompt.BrainstormContext{Topic: topic.Name, Description: topic.Description, QuestionsLeft: maxQuestions - asked}
	for _, r := range rounds {
		if r.ID == card.RoundID {
			c.Message = r.Text
		}
	}
	// attachments: <ProjectBrainstormDir>/<topic>/<stored>
	dir := ""
	if t.filesRoot != "" {
		dir = filepath.Join(config.ProjectBrainstormDir(t.filesRoot, p.ID), strconv.FormatInt(topic.ID, 10))
	}
	for _, f := range files {
		c.Files = append(c.Files, prompt.FileRef{Name: f.Name, Path: filepath.Join(dir, f.Stored)})
	}

	for _, x := range cards {
		if x.Status != store.CardDone {
			continue
		}
		mine := x.AgentID == a.ID
		earlier := x.RoundID < card.RoundID
		switch x.Kind {
		case store.CardIdea, store.CardWild:
			idea := prompt.BrainstormIdea{Author: names[x.AgentID], Kind: x.Kind, Title: x.Title, Text: x.Text, Basis: x.Basis,
				CombinedFrom: combinedFrom(cards, x)}
			switch {
			case x.Picked: // picked ideas are seen by everyone, in full
				c.Picked = append(c.Picked, idea)
			case earlier && !mine: // from earlier rounds only the title, so it does not repeat them (its own are in Own)
				c.Unpicked = append(c.Unpicked, x.Title)
			}
			if mine {
				c.Own = append(c.Own, idea)
			}
			// a sibling idea/wild of the same agent in the same round: the card asks for another idea
			if mine && x.RoundID == card.RoundID && x.ID != card.ID && !x.Combined() {
				c.Another = true
			}
		case store.CardQuestion:
			// answered questions: from earlier rounds of everyone, from the current round only its own
			if x.Answer == "" || !(earlier || mine && x.RoundID == card.RoundID) {
				continue
			}
			qa := prompt.BrainstormQA{Question: x.Title, Answer: x.Answer}
			if !mine {
				qa.Author = names[x.AgentID]
			}
			if x.Text != "" && x.Text != x.Title {
				qa.Question += " " + x.Text
			}
			c.QA = append(c.QA, qa)
		}
	}
	return prompt.BrainstormTurn(c), nil
}

// combinedFrom: "A + B" (the titles of the sources) for a combined idea, otherwise empty.
func combinedFrom(cards []store.BrainstormCard, c store.BrainstormCard) string {
	if !c.Combined() {
		return ""
	}
	title := func(id *int64) string {
		for _, x := range cards {
			if x.ID == *id {
				return x.Title
			}
		}
		return "?"
	}
	return title(c.SourceA) + " + " + title(c.SourceB)
}

// combineTurn writes the combine turn: the picked ideas (without the two sources) and the sources with authors.
func (t *Team) combineTurn(topic store.BrainstormTopic, files []store.BrainstormFile, cards []store.BrainstormCard,
	names map[int64]string, card store.BrainstormCard) string {
	author := func(id int64) string {
		if n, ok := names[id]; ok {
			return n
		}
		return t.authorOf(id) // deleted agent
	}
	idea := func(x store.BrainstormCard) prompt.BrainstormIdea {
		return prompt.BrainstormIdea{Author: author(x.AgentID), Kind: x.Kind, Title: x.Title, Text: x.Text, Basis: x.Basis,
			CombinedFrom: combinedFrom(cards, x)}
	}
	c := prompt.BrainstormCombine{Topic: topic.Name, Description: topic.Description}
	dir := ""
	if t.filesRoot != "" {
		dir = filepath.Join(config.ProjectBrainstormDir(t.filesRoot, topic.ProjectID), strconv.FormatInt(topic.ID, 10))
	}
	for _, f := range files {
		c.Files = append(c.Files, prompt.FileRef{Name: f.Name, Path: filepath.Join(dir, f.Stored)})
	}
	for _, x := range cards {
		switch {
		case x.ID == *card.SourceA:
			c.A = idea(x)
		case x.ID == *card.SourceB:
			c.B = idea(x)
		case isIdea(x) && x.Picked:
			c.Picked = append(c.Picked, idea(x))
		}
	}
	return prompt.BrainstormCombineTurn(c)
}

// BrainstormReply is the brainstorm_reply tool: the agent's reply becomes the run's card.
func (t *Team) BrainstormReply(c mcp.Caller, in mcp.BrainstormReplyInput) (string, error) {
	if c.BrainstormCardID == 0 {
		return "", errors.New("brainstorm_reply is only available in a brainstorming run")
	}
	t.work.Lock()
	defer t.work.Unlock()

	card, err := t.st.GetCard(c.BrainstormCardID)
	if err != nil {
		return "", err
	}
	if card.Status != store.CardRunning || card.RunID != c.RunID {
		return "", errors.New("You already answered this card.")
	}
	kind := strings.TrimSpace(in.Kind)
	title, text, basis := strings.TrimSpace(in.Title), strings.TrimSpace(in.Text), strings.TrimSpace(in.Basis)
	switch {
	case kind != store.CardIdea && kind != store.CardWild && kind != store.CardQuestion:
		return "", errors.New("kind must be idea, wild or question")
	case title == "" || utf8.RuneCountInString(title) > 120:
		return "", errors.New("title is required: 1-120 characters")
	case text == "" || utf8.RuneCountInString(text) > 4000:
		return "", errors.New("text is required: 1-4000 characters")
	case utf8.RuneCountInString(basis) > 500:
		return "", errors.New("basis is too long: at most 500 characters")
	}
	if kind == store.CardQuestion && card.Combined() {
		return "", errors.New("Do not ask questions; combine the two ideas.")
	}
	var options []string
	if kind == store.CardQuestion {
		for _, o := range in.Options {
			o = strings.TrimSpace(o)
			if o == "" || utf8.RuneCountInString(o) > 80 {
				return "", errors.New("each option must have 1-80 characters")
			}
			options = append(options, o)
		}
		if len(options) < 2 || len(options) > 5 {
			return "", errors.New("a question needs 2-5 options")
		}
		asked, err := t.st.QuestionsAsked(card.RoundID, card.AgentID)
		if err != nil {
			return "", err
		}
		if asked >= maxQuestions {
			return "", fmt.Errorf("You already asked %d questions in this round; propose an idea with what you know.", maxQuestions)
		}
	}
	if err := t.st.FinishCard(card.ID, kind, title, text, basis, options); err != nil {
		if errors.Is(err, store.ErrConflict) {
			return "", errors.New("You already answered this card.")
		}
		return "", err
	}
	t.emit(c.ProjectID, "brainstorm", map[string]int64{"topicId": card.TopicID})
	if kind == store.CardQuestion {
		return "Your question is on the topic; the user will answer it. Stop here.", nil
	}
	return "Your idea is on the topic. Stop here.", nil
}

// finishCard is the end of a brainstorming run (from recordOutcome, after FinishRun and tokens):
// the topic's session, then the card's state. Nothing in the agent's chat.
func (t *Team) finishCard(ar activeRun, agentID int64, hash string, o runner.Outcome) error {
	defer t.emit(ar.projectID, "brainstorm", map[string]int64{"topicId": ar.topicID})
	// an unsaved session only starts a new one next time; the card must still be closed,
	// otherwise it stays running with no run behind it
	card, err := t.st.GetCard(ar.cardID)
	if err != nil {
		log.Printf("brainstorm card %d: %v", ar.cardID, err)
		return nil // the emit above still goes out: the UI rereads the topic
	}
	// combining starts without a session and does not save it: the topic's session stays that of the ideas
	if o.SessionID != "" && !card.Combined() {
		if err := t.st.SetBrainstormSession(ar.topicID, agentID, o.SessionID, hash); err != nil {
			log.Printf("brainstorm card %d: saving session: %v", ar.cardID, err)
		}
	}
	if card.Status == store.CardDone {
		return nil // it replied with brainstorm_reply
	}
	switch {
	case o.Status == store.RunStopped:
		return t.st.SetCardState(card.ID, store.CardStopped, o.RunID, "")
	case o.Status == store.RunFailed && runner.IsAuthError(o.Error):
		// the account failed: the card is Failed (with Retry), the project goes on pause as with any run.
		// Not waiting: on pause brainstorming keeps going, the card would restart endlessly with the account down
		if err := t.st.SetCardState(card.ID, store.CardFailed, o.RunID, o.Error); err != nil {
			return err
		}
		a, err := t.st.GetAgent(agentID)
		if err != nil {
			return err
		}
		return t.authFailed(ar, a, o.Error)
	case o.Status == store.RunFailed:
		return t.st.SetCardState(card.ID, store.CardFailed, o.RunID, o.Error)
	}
	// it finished without brainstorm_reply: the final text becomes the idea (first line = title)
	text := strings.TrimSpace(o.Result)
	if text == "" {
		return t.st.SetCardState(card.ID, store.CardFailed, o.RunID, "The agent gave no answer.")
	}
	title, _, _ := strings.Cut(text, "\n")
	title = strings.TrimSpace(title)
	if r := []rune(title); len(r) > 120 {
		title = string(r[:120])
	}
	return t.st.FinishCard(card.ID, store.CardIdea, title, text, "", nil)
}

// BrainstormError: a rejected brainstorming request (bad data), with the reason for the user.
type BrainstormError string

func (e BrainstormError) Error() string { return string(e) }

// CardStateError: the action does not match the card's state (e.g. Pick on a waiting card).
type CardStateError string

func (e CardStateError) Error() string { return string(e) }

// NewRound saves the user's message in the topic and one waiting card for each
// participant that still exists; the cards start when the agents are free (Reconcile).
func (t *Team) NewRound(topicID int64, text string) (store.BrainstormRound, []store.BrainstormCard, error) {
	text = strings.TrimSpace(text)
	if text == "" || utf8.RuneCountInString(text) > 4000 {
		return store.BrainstormRound{}, nil, BrainstormError("The message must have 1-4000 characters.")
	}
	t.work.Lock()
	topic, err := t.st.GetTopic(topicID)
	if err != nil {
		t.work.Unlock()
		return store.BrainstormRound{}, nil, err
	}
	if topic.Archived {
		t.work.Unlock()
		return store.BrainstormRound{}, nil, BrainstormError("The topic is archived.")
	}
	// ListAgents does not return deleted agents
	agents, err := t.st.ListAgents(topic.ProjectID)
	if err != nil {
		t.work.Unlock()
		return store.BrainstormRound{}, nil, err
	}
	var ids []int64
	for _, a := range agents {
		if slices.Contains(topic.Participants, a.ID) {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		t.work.Unlock()
		return store.BrainstormRound{}, nil, BrainstormError("The topic has no participants.")
	}
	r := store.BrainstormRound{TopicID: topic.ID, Text: text}
	cards, err := t.st.AddRound(&r, ids)
	t.work.Unlock()
	if err != nil {
		return store.BrainstormRound{}, nil, err
	}
	t.emit(topic.ProjectID, "brainstorm", map[string]int64{"topicId": topic.ID})
	t.Kick(topic.ProjectID)
	return r, cards, nil
}

// cardAction is the common path of actions on a card: under t.work it reads the card and applies fn,
// then notifies the UI and wakes the project (a new or resumed card may start).
// With active, the action is refused on an archived topic (it adds or resumes cards that would not start).
func (t *Team) cardAction(cardID int64, active bool, fn func(card store.BrainstormCard) error) error {
	t.work.Lock()
	card, err := t.st.GetCard(cardID)
	var topic store.BrainstormTopic
	if err == nil {
		topic, err = t.st.GetTopic(card.TopicID)
	}
	if err == nil && active && topic.Archived {
		err = CardStateError("The topic is archived.")
	}
	if err == nil {
		err = fn(card)
	}
	projectID := topic.ProjectID
	t.work.Unlock()
	if err != nil {
		return err
	}
	t.emit(projectID, "brainstorm", map[string]int64{"topicId": card.TopicID})
	t.Kick(projectID)
	return nil
}

// isIdea: the card is a finished idea (regular or wild).
func isIdea(c store.BrainstormCard) bool {
	return c.Status == store.CardDone && (c.Kind == store.CardIdea || c.Kind == store.CardWild)
}

// AnswerCardQuestion saves the user's answer to the agent's question and puts a new card
// waiting for the same agent and round: on the next run the agent comes with the idea.
// (The name AnswerQuestion is taken by the ask_user questions.)
func (t *Team) AnswerCardQuestion(cardID int64, answer string) error {
	answer = strings.TrimSpace(answer)
	if answer == "" || utf8.RuneCountInString(answer) > 4000 {
		return BrainstormError("The answer must have 1-4000 characters.")
	}
	return t.cardAction(cardID, false, func(card store.BrainstormCard) error {
		// the answer and the new card in one transaction: no saved answer with an agent that no longer comes
		if _, err := t.st.AnswerCardWithFollowUp(card.ID, answer); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return CardStateError("This card is not an open question.")
			}
			return err
		}
		return nil
	})
}

// AnotherIdea asks the agent for one more idea on the same message (new card in the same round).
func (t *Team) AnotherIdea(cardID int64) error {
	return t.cardAction(cardID, true, func(card store.BrainstormCard) error {
		if !isIdea(card) {
			return CardStateError("Another idea works only on an idea.")
		}
		if card.Combined() {
			return CardStateError("Another idea does not work on a combined idea.")
		}
		next := store.BrainstormCard{TopicID: card.TopicID, RoundID: card.RoundID, AgentID: card.AgentID}
		return t.st.AddCard(&next)
	})
}

// Combine puts a new card (waiting) in which the chosen agent combines two finished ideas of the topic.
func (t *Team) Combine(topicID, aID, bID, agentID int64) (store.BrainstormCard, error) {
	t.work.Lock()
	card, projectID, err := t.combineLocked(topicID, aID, bID, agentID)
	t.work.Unlock()
	if err != nil {
		return store.BrainstormCard{}, err
	}
	t.emit(projectID, "brainstorm", map[string]int64{"topicId": topicID})
	t.Kick(projectID)
	return card, nil
}

func (t *Team) combineLocked(topicID, aID, bID, agentID int64) (store.BrainstormCard, int64, error) {
	topic, err := t.st.GetTopic(topicID)
	if err != nil {
		return store.BrainstormCard{}, 0, err
	}
	if topic.Archived {
		return store.BrainstormCard{}, 0, CardStateError("The topic is archived.")
	}
	if aID == bID {
		return store.BrainstormCard{}, 0, CardStateError("Pick two different ideas to combine.")
	}
	var src [2]store.BrainstormCard
	for i, id := range []int64{aID, bID} {
		c, err := t.st.GetCard(id)
		if err != nil {
			return store.BrainstormCard{}, 0, err
		}
		if c.TopicID != topicID || !isIdea(c) {
			return store.BrainstormCard{}, 0, CardStateError("Only finished ideas of this topic can be combined.")
		}
		src[i] = c
	}
	agents, err := t.st.ListAgents(topic.ProjectID)
	if err != nil {
		return store.BrainstormCard{}, 0, err
	}
	if _, ok := store.FindAgent(agents, agentID); !ok || !slices.Contains(topic.Participants, agentID) {
		return store.BrainstormCard{}, 0, BrainstormError("The agent is not a participant of this topic.")
	}
	card := store.BrainstormCard{TopicID: topicID, RoundID: max(src[0].RoundID, src[1].RoundID), AgentID: agentID,
		SourceA: &src[0].ID, SourceB: &src[1].ID}
	if err := t.st.AddCard(&card); err != nil {
		return store.BrainstormCard{}, 0, err
	}
	return card, topic.ProjectID, nil
}

// EditCombined changes the title and text of a finished combined idea (edited by the user).
func (t *Team) EditCombined(cardID int64, title, text string) error {
	title, text = strings.TrimSpace(title), strings.TrimSpace(text)
	if title == "" || utf8.RuneCountInString(title) > 120 {
		return BrainstormError("The title must have 1-120 characters.")
	}
	if text == "" || utf8.RuneCountInString(text) > 4000 {
		return BrainstormError("The text must have 1-4000 characters.")
	}
	return t.cardAction(cardID, false, func(card store.BrainstormCard) error {
		if err := t.st.EditCard(card.ID, title, text); err != nil {
			if errors.Is(err, store.ErrConflict) {
				return CardStateError("Only a finished combined idea can be edited.")
			}
			return err
		}
		return nil
	})
}

// RunNow: the card starts ahead of the agent's next queued task (after the current run).
func (t *Team) RunNow(cardID int64) error {
	return t.cardAction(cardID, true, func(card store.BrainstormCard) error {
		if card.Status != store.CardWaiting {
			return CardStateError("Run now works only on a waiting card.")
		}
		return t.st.SetCardPriority(card.ID, true)
	})
}

// RetryCard puts a stopped or failed card back to waiting.
func (t *Team) RetryCard(cardID int64) error {
	return t.cardAction(cardID, true, func(card store.BrainstormCard) error {
		if card.Status != store.CardStopped && card.Status != store.CardFailed {
			return CardStateError("Retry works only on a stopped or failed card.")
		}
		return t.st.SetCardState(card.ID, store.CardWaiting, "", "")
	})
}

// PickCard pins (or unpins) the idea in the topic's Picked area.
func (t *Team) PickCard(cardID int64, picked bool) error {
	return t.cardAction(cardID, false, func(card store.BrainstormCard) error {
		if !isIdea(card) {
			return CardStateError("Only ideas can be picked.")
		}
		return t.st.SetCardPicked(card.ID, picked)
	})
}

// pickedIdeas returns the topic's picked ideas, in creation order.
func (t *Team) pickedIdeas(topicID int64) ([]store.BrainstormCard, error) {
	cards, err := t.st.TopicCards(topicID)
	if err != nil {
		return nil, err
	}
	var out []store.BrainstormCard
	for _, c := range cards {
		if isIdea(c) && c.Picked {
			out = append(out, c)
		}
	}
	return out, nil
}

// authorOf: the name of the agent that gave the card, also for a deleted agent.
func (t *Team) authorOf(agentID int64) string {
	if a, err := t.st.GetAgent(agentID); err == nil {
		return a.Name
	}
	return "Unknown agent"
}

// SendToLead sends the picked ideas to the chosen lead, as a user message: it is a chat request,
// so the lead can start tasks from it (start_task / create_task).
func (t *Team) SendToLead(topicID, leadID int64) (store.Message, error) {
	t.work.Lock()
	m, projectID, err := t.sendToLeadLocked(topicID, leadID)
	t.work.Unlock()
	if err != nil {
		return store.Message{}, err
	}
	t.Kick(projectID)
	return m, nil
}

func (t *Team) sendToLeadLocked(topicID, leadID int64) (store.Message, int64, error) {
	topic, err := t.st.GetTopic(topicID)
	if err != nil {
		return store.Message{}, 0, err
	}
	agents, err := t.st.ListAgents(topic.ProjectID)
	if err != nil {
		return store.Message{}, 0, err
	}
	lead, ok := store.FindAgent(agents, leadID)
	if !ok {
		return store.Message{}, 0, BrainstormError("The lead is not in this project.")
	}
	if r := store.RolesOf(lead, agents); !r.IsLead && !r.IsRoot {
		return store.Message{}, 0, BrainstormError(lead.Name + " is not a lead.")
	}
	ideas, err := t.pickedIdeas(topic.ID)
	if err != nil {
		return store.Message{}, 0, err
	}
	if len(ideas) == 0 {
		return store.Message{}, 0, BrainstormError("Pick at least one idea first.")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "From the brainstorm %q: turn these picked ideas into tasks.", topic.Name)
	// link to the topic (UI route), so the user can get back from chat
	fmt.Fprintf(&b, "\nTopic: #/p/%d/brainstorm/%d", topic.ProjectID, topic.ID)
	all, err := t.st.TopicCards(topic.ID)
	if err != nil {
		return store.Message{}, 0, err
	}
	for i, c := range ideas {
		fmt.Fprintf(&b, "\n\n%d. %s (by %s)\n%s", i+1, c.Title, t.authorOf(c.AgentID), c.Text)
		if from := combinedFrom(all, c); from != "" {
			fmt.Fprintf(&b, "\nCombined from: %s", from)
		}
	}
	m, err := t.addUserMessage(lead, b.String(), nil, false, false)
	return m, topic.ProjectID, err
}

// BrainstormMarkdown writes the topic summary for Files: the description, the picked ideas and
// the answered questions. The name is fixed per topic (with the id, so two topics with the same
// slug do not overwrite each other), so a new save replaces it.
func (t *Team) BrainstormMarkdown(topicID int64) (string, []byte, error) {
	t.work.Lock()
	defer t.work.Unlock()
	topic, err := t.st.GetTopic(topicID)
	if err != nil {
		return "", nil, err
	}
	cards, err := t.st.TopicCards(topic.ID)
	if err != nil {
		return "", nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n", topic.Name)
	if topic.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", topic.Description)
	}
	b.WriteString("\n## Picked ideas\n")
	n := 0
	for _, c := range cards {
		if !isIdea(c) || !c.Picked {
			continue
		}
		n++
		wild := ""
		if c.Kind == store.CardWild {
			wild = " (wild)"
		}
		fmt.Fprintf(&b, "\n### %s%s\n\n*By %s*\n\n%s\n", c.Title, wild, t.authorOf(c.AgentID), c.Text)
		if from := combinedFrom(cards, c); from != "" {
			fmt.Fprintf(&b, "\nCombined from: %s\n", from)
		}
		if c.Basis != "" {
			fmt.Fprintf(&b, "\nBased on: %s\n", c.Basis)
		}
	}
	if n == 0 {
		b.WriteString("\nNo picked ideas yet.\n")
	}
	header := false
	for _, c := range cards {
		if c.Status != store.CardDone || c.Kind != store.CardQuestion || c.Answer == "" {
			continue
		}
		if !header {
			b.WriteString("\n## Questions\n")
			header = true
		}
		q := c.Title
		if c.Text != "" && c.Text != c.Title {
			q += " " + c.Text
		}
		fmt.Fprintf(&b, "\n**%s** (%s)\n\nAnswer: %s\n", q, t.authorOf(c.AgentID), c.Answer)
	}
	return fmt.Sprintf("brainstorm-%d-%s.md", topic.ID, topicSlug(topic.Name)), []byte(b.String()), nil
}

// topicSlug turns the topic name into a file name: lowercase letters, digits and "-".
func topicSlug(name string) string {
	var b strings.Builder
	dash := true // true at the start: we do not start with "-"
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if len(slug) > 60 {
		slug = strings.Trim(slug[:60], "-")
	}
	if slug == "" {
		return "topic"
	}
	return slug
}
