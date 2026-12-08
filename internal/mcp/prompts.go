package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func registerPrompts(srv *mcp.Server, profile Profile) {
	srv.AddPrompt(&mcp.Prompt{
		Name:        "getting-started",
		Title:       "Get started with Suno",
		Description: "Overview of available Suno workflows and example steps to generate, poll, and download music.",
	}, func(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		var b strings.Builder
		b.WriteString("You are connected to the Suno MCP server.\n\n")
		b.WriteString("Core workflow:\n")
		b.WriteString("1. Call `audio-create` (Simple mode with `description`, or Custom mode with `lyrics` and `style`) to start a song generation. It returns a `task_id`.\n")
		b.WriteString("2. Call `task-wait` with that `task_id` (defaults to `until: \"complete\"`) to wait for the finished clips and audio URLs.\n")
		b.WriteString("3. Use returned clip `id` values for follow-up operations: `audio-covers-create`, `audio-extensions-create`, `audio-infill-create`, `audio-full-song`, `audio-mashups-create`, `audio-vocals-create`, `audio-instrumental-create`, `audio-stems-create`, `audio-midi`, `voice-from-audio`, or `audio-download`.\n")
		b.WriteString("4. Standalone synchronous helpers: `lyrics-create` and `styles-upsample`, plus `sounds-create` and `speech-create` for SFX and spoken word.\n")
		if profile == ProfileDirect {
			b.WriteString("\nAdditional tools available: `audio-retrieve`, `audio-wait`, `audio-analysis`, `audio-lyrics-alignment`, `audio-waveform`, `file-create`, `file-retrieve`, `audio-upload`, `midi-upload`, `task-retrieve`, `voice-retrieve`, `voice-phrase`, and `voice-create`.\n")
		}
		return &mcp.GetPromptResult{
			Description: "Suno MCP workflow guide",
			Messages: []*mcp.PromptMessage{
				{
					Role: "user",
					Content: &mcp.TextContent{
						Text: b.String(),
					},
				},
			},
		}, nil
	})
}
