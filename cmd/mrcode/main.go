package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/mohamedhajeri/mr-code/internal/agent"
	"github.com/mohamedhajeri/mr-code/internal/provider"
	"github.com/mohamedhajeri/mr-code/internal/provider/openai"
	"github.com/mohamedhajeri/mr-code/internal/tools"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "mrcode:", err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("mrcode %s\n", version)
			return nil
		case "help", "--help", "-h":
			fmt.Print("Mr. Code — terminal coding agent\n\nUsage:\n  mrcode [--help|--version]\n\nRun from the project directory. Configure MR_CODE_MODEL and MR_CODE_API_KEY (or compatible OPENAI_* variables).\n")
			return nil
		default:
			return fmt.Errorf("unknown command %q (try mrcode --help)", os.Args[1])
		}
	}
	model := os.Getenv("MR_CODE_MODEL")
	if model == "" {
		model = os.Getenv("OPENAI_MODEL")
	}
	if model == "" {
		return errors.New("set MR_CODE_MODEL (or OPENAI_MODEL) to your provider model")
	}
	baseURL := os.Getenv("MR_CODE_BASE_URL")
	if baseURL == "" {
		baseURL = os.Getenv("OPENAI_BASE_URL")
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	apiKey := os.Getenv("MR_CODE_API_KEY")
	if apiKey == "" {
		apiKey = os.Getenv("OPENAI_API_KEY")
	}
	providerClient, err := openai.New(openai.Config{BaseURL: baseURL, APIKey: apiKey, Model: model})
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	project, err := tools.NewProject(root, approve)
	if err != nil {
		return err
	}
	registry, err := agent.NewToolRegistry(project.Tools()...)
	if err != nil {
		return err
	}
	fmt.Printf("Mr. Code — model-led coding agent\nProject: %s\nProvider: %s (%s)\nTools: list_files, read_file, search_files, write_file, run_command\nWrites and commands require approval. Type /quit to exit.\n\n", root, baseURL, model)
	messages := []provider.Message{{Role: "system", Content: "You are Mr. Code, a coding agent working in the selected project root. Use provided tools when project inspection or changes are needed. Never claim an action succeeded unless a tool result confirms it. The owner approves writes and commands. Be direct, explain meaningful decisions, and report checks actually run."}}
	ag := &agent.Agent{
		Provider: providerClient, Model: model, Tools: registry, MaxToolRounds: 12,
		OnToolCall: func(call provider.ToolCall) {
			fmt.Printf("\n[tool] %s %s\n", call.Name, call.Arguments)
		},
		OnToolResult: func(_ provider.ToolCall, result agent.ToolResult, err error) {
			if err != nil {
				fmt.Printf("[tool error] %v\n", err)
			} else {
				fmt.Printf("[tool result] %s\n", truncate(result.Content, 1200))
			}
		},
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1024*1024)
	for {
		fmt.Print("you> ")
		if !scanner.Scan() {
			break
		}
		input := strings.TrimSpace(scanner.Text())
		if input == "" {
			continue
		}
		if input == "/quit" || input == "/exit" {
			break
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		fmt.Print("\nmr-code> ")
		turn, runErr := ag.RunTurn(ctx, messages, input)
		stop()
		fmt.Print("\n\n")
		if len(turn.Messages) > 0 {
			messages = turn.Messages
		}
		if runErr != nil {
			if errors.Is(runErr, context.Canceled) {
				fmt.Println("[run canceled]")
				continue
			}
			if errors.Is(runErr, io.EOF) {
				continue
			}
			fmt.Printf("[run stopped] %v\n", runErr)
		}
	}
	return scanner.Err()
}

func approve(ctx context.Context, action, detail string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	fmt.Printf("\nApproval required: %s\n%s\nApprove? [y/N] ", action, detail)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && len(line) == 0 {
		return false, err
	}
	answer := strings.TrimSpace(strings.ToLower(line))
	return answer == "y" || answer == "yes", nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "…[truncated]"
}
