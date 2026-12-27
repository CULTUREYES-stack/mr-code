package tools

// Limits are the sizes and waits the tools work within. Each one is a setting
// the owner changes with /settings; these are the starting values.
var Limits = struct {
	// ReadKB, CommandKB, SearchKB and SearchMatches start at 0: as much as the
	// model has room for (agent.ResultRoom).

	// ReadKB is the most of a file one read_file result holds; a longer file
	// is read in parts.
	ReadKB int
	// FileKB is the largest picture a read opens and largest file a search
	// looks in.
	FileKB int
	// EditKB is the largest file an edit rewrites.
	EditKB int
	// CommandKB is how much of a command's output is kept.
	CommandKB int
	// ListShown is how many paths a listing shows before it groups by folder.
	ListShown int
	// SearchMatches and SearchKB bound one search result.
	SearchMatches, SearchKB int
	// WebKB and WebSeconds bound one web fetch.
	WebKB, WebSeconds int
	// LSPSeconds is how long a language server may take to answer;
	// EditCheckSeconds how long an edit waits for the errors it finds.
	LSPSeconds, EditCheckSeconds int
	// CheckpointDays is how long undo keeps a step; CheckpointFileMB is the
	// largest file a checkpoint stores (a bigger one is named, not stored).
	CheckpointDays, CheckpointFileMB int
	// StuckMinutes: a check quiet this long, with no output and no
	// processor use, is told to the owner; 0 never tells.
	StuckMinutes int
}{StuckMinutes: 3, CheckpointDays: 7, CheckpointFileMB: 20, ReadKB: 0, FileKB: 4096, EditKB: 2048, CommandKB: 0, ListShown: 400, SearchMatches: 0, SearchKB: 0, WebKB: 1024, WebSeconds: 30, LSPSeconds: 60, EditCheckSeconds: 3}
