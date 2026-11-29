package cartograph

import (
	"fmt"
	"strings"

	"hobstack/internal/store"
)

const systemPrompt = `You draw the map of a software project for its owner, who wants to understand quickly how it ` +
	`works. You only read: do not change anything. Rules:
- Read the code before drawing (README, CLAUDE.md, entry points, the main packages, routes, queues, database code). ` +
	`Draw only what the code shows; never invent parts or connections.
- Keep each diagram readable: at most about 25 nodes. Split a big area into several diagrams rather than one huge one.
- Use flowchart for structure and data flow (flowchart LR or TD), sequenceDiagram for a flow between parts over time.
- Node ids are short and plain (api, worker, db); labels say what the part is.
- Save each diagram with mcp__team__save_diagram. In notes, write in markdown what the diagram shows and list the ` +
	`main files it is based on, as paths relative to their folder.
- Fill nodes for the nodes that stand for one file (or a file and line), with the folder id from the list.
- Labels with special characters go in quotes: a["Checkout (web)"].
- If save_diagram returns an error, fix the diagram and save it again.`

func turnPrompt(in Input, current []store.Diagram) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Project: %s\n", in.Name)
	if g := strings.TrimSpace(in.Goal); g != "" {
		fmt.Fprintf(&b, "Goal: %s\n", g)
	}
	b.WriteString("\nFolders you can read (use the id in nodes):\n")
	for _, f := range in.Folders {
		fmt.Fprintf(&b, "- [folder %d] %s / %s: %s\n", f.ID, f.Project, f.Name, f.Path)
	}
	if len(in.Linked) > 0 {
		b.WriteString("\nLinked projects (their folders are in the list above):\n")
		for _, l := range in.Linked {
			fmt.Fprintf(&b, "- %s: %s\n", l.Name, strings.TrimSpace(l.Goal))
		}
	}
	if len(in.Traffic) > 0 {
		b.WriteString("\nRequests between the projects through HobStack (what the agents asked each other):\n")
		for _, t := range in.Traffic {
			fmt.Fprintf(&b, "- %s -> %s: %d questions, %d work requests\n", t.From, t.To, t.Questions, t.Work)
			for _, r := range t.Recent {
				fmt.Fprintf(&b, "  - %s\n", r)
			}
		}
	}

	switch in.Mode {
	case ModeFull:
		b.WriteString("\nTask: draw the whole map. Save one diagram with key overview (the main parts and data stores), " +
			"2-5 diagrams of the most important flows")
		if len(in.Linked) > 0 {
			b.WriteString(", and one diagram with key links showing how this project talks to the linked projects " +
				"(APIs, queues, shared databases, files)")
		}
		b.WriteString(".")
		if len(current) > 0 {
			b.WriteString(" The map already has the diagrams below: update the ones that changed (same key), keep the ones " +
				"that are still right as they are (do not save them again), and delete with mcp__team__delete_diagram " +
				"only those that no longer match the code.")
		}
		b.WriteString("\n")
		writeDiagrams(&b, current, "")
	case ModeOne:
		fmt.Fprintf(&b, "\nTask: redraw only the diagram %q so it matches the code now. Save it with the same key.\n", in.Key)
		writeDiagrams(&b, current, in.Key)
	case ModeFix:
		fmt.Fprintf(&b, "\nTask: the diagram %q does not render. Mermaid says:\n%s\nFix the source (keep what it shows) and "+
			"save it with the same key.\n", in.Key, in.ParseError)
		writeDiagrams(&b, current, in.Key)
	case ModeAsk:
		fmt.Fprintf(&b, "\nTask: the owner asks:\n%s\nDraw one diagram (two if it really needs them) that answers it. Use a new "+
			"key, or the key of an existing diagram below if it covers the same thing.\n", in.Ask)
		writeTitles(&b, current)
	}
	return b.String()
}

// writeDiagrams writes the current diagrams (only = one key; "" = all).
func writeDiagrams(b *strings.Builder, current []store.Diagram, only string) {
	for _, d := range current {
		if only != "" && d.Key != only {
			continue
		}
		fmt.Fprintf(b, "\n### %s (key %s)\n```mermaid\n%s\n```\n", d.Title, d.Key, d.Mermaid)
		if d.Notes != "" {
			fmt.Fprintf(b, "Notes:\n%s\n", d.Notes)
		}
	}
}

func writeTitles(b *strings.Builder, current []store.Diagram) {
	if len(current) == 0 {
		return
	}
	b.WriteString("\nThe map already has:\n")
	for _, d := range current {
		fmt.Fprintf(b, "- %s (key %s)\n", d.Title, d.Key)
	}
}
