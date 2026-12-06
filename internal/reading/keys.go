package reading

// KeyParts says which parts read each key of the Type format, by its path
// in schema/type.schema.json: "transitions[].guard", "accepts_reactions.*.moves".
// Every key is here or in LeftOut, never both (keys_test.go).
var KeyParts = map[string][]Part{
	"id":            {Starts, NoLifecycle},
	"initial_state": {Starts},

	"fields[].writable_by":           {FieldKernel, FieldRoles, FieldAgentsOnly, FieldAgents, FieldAgentsRoles},
	"fields[].unique_among_siblings": {FieldUnique},

	"states[].frozen":          {Frozen},
	"states[].requester_only":  {RequesterOnly},
	"states[].claim":           {Claim, WaitsClaimant},
	"states[].waits_on":        {Waits, WaitsRequester},
	"states[].timer.after":     {Timer, TimerWaits},
	"states[].timer.to":        {Timer},
	"states[].at.field":        {AtTimer},
	"states[].at.to":           {AtTimer},
	"states[].acting[].id":     {Acting, ActingAt},
	"states[].acting[].after":  {Acting},
	"states[].acting[].every":  {ActingEvery},
	"states[].acting[].max":    {Acting},
	"states[].acting[].hook":   {Acting, ActingAt},
	"states[].acting[].at":     {ActingAt},
	"states[].acting[].when":   {ActingAtWhen},
	"states[].acting[].sets":   {ActingAtSets},
	"transitions[].from":       {Move, Final, Closed},
	"transitions[].to":         {Move, Closed},
	"transitions[].guard":      {MoveGuard},
	"transitions[].required":   {MoveRequired},
	"transitions[].given":      {MoveGiven},
	"transitions[].allowed":    {WhoStaff, WhoCreator, WhoRole, WhoField, WhoPrincipal, WhoTimer, WhoHook, WhoNobody, Waits},
	"transitions[].except":     {ExceptCreator, ExceptContainerCreatr},
	"transitions[].escape":     {MoveEscape, HoldEscape, HoldNone},
	"transitions[].release":    {MoveRelease},
	"transitions[].clears":     {MoveClears},
	"transitions[].sets":       {MoveSets},
	"hooks[].id":               {Check, Enrich, Action, Acting, ActingAt, ReactionHook},
	"hooks[].on":               {Check, Enrich, Action, Acting, ActingAt, ReactionHook},
	"hooks[].state":            {Enrich, Action},
	"hooks[].from":             {Check},
	"hooks[].to":               {Check},
	"hooks[].reaction":         {ReactionHook},
	"hooks[].kind":             {Check, Enrich, Action, Hold},
	"hooks[].action":           {Check, Enrich, Action, Acting, ActingAt, ReactionHook},
	"hooks[].reads":            {Check, Enrich, Action, Acting, ActingAt, ReactionHook, HoldFrozen},
	"hooks[].writes":           {CheckCorrect, Enrich, ActionWrites},
	"hooks[].fallback":         {EnrichFallbk},
	"links[].name":             {Link},
	"links[].inverse":          {Link},
	"links[].targets":          {Link},
	"links[].max":              {LinkOne},
	"links[].inverse_max":      {LinkInverseOne},
	"links[].writable_by":      {LinkKernel, LinkRoles},
	"links[].resolve.on_enter": {Resolve},
	"links[].resolve.state":    {Resolve},
	"links[].resolve.field":    {Resolve},
	"links[].resolve.equals":   {Resolve},
	"incoming[].name":          {Incoming},
	"incoming[].link":          {Incoming},
	"incoming[].from":          {Incoming},
	"rollups[].id":             {Rollup},
	"rollups[].over":           {Rollup},
	"rollups[].count_by":       {Rollup},

	"reactions[].id":            {Held, Undo, MoveLink, MoveContainer, MoveChildren, CreatedInsideSelf, CreatedInsideChildren, Create, Set},
	"reactions[].kind":          {Held, Hold, Undo, MoveLink, MoveContainer, MoveChildren, CreatedInsideSelf, CreatedInsideChildren, Create, Set},
	"reactions[].on":            {CreatedInsideSelf, CreatedInsideChildren, Undo, MoveLink, MoveContainer, MoveChildren, Create, Set},
	"reactions[].state":         {Held, Undo, MoveLink, MoveContainer, MoveChildren, Create, Set},
	"reactions[].from":          {ReactionFrom, Held, Undo, CreatedInsideSelf},
	"reactions[].to":            {MoveLink, MoveContainer, MoveChildren, CreatedInsideSelf},
	"reactions[].when":          {ReactionWhen},
	"reactions[].on_guard":      {ReactionSkip},
	"reactions[].link":          {Held, MoveLink},
	"reactions[].target":        {MoveContainer, Set},
	"reactions[].target_from":   {MoveLink, MoveContainer, MoveChildren},
	"reactions[].for_each":      {CreateForEach},
	"reactions[].by":            {CreatedByCreator, CreatedByOther, CreatedByAnyone},
	"reactions[].undoes":        {Undo},
	"reactions[].type":          {Create},
	"reactions[].version":       {Create},
	"reactions[].of":            {CreatedInsideSelf, CreatedInsideChildren},
	"reactions[].children.of":   {MoveChildren, CreatedInsideChildren},
	"reactions[].children.when": {MoveChildrenWhen},
	"reactions[].fields":        {Create},
	"reactions[].add":           {Held},
	"reactions[].set":           {Set},

	"invariants[].id":   {Invariant},
	"invariants[].rule": {Invariant},

	"accepts_reactions.*.fields":  {ConsentAdd, ConsentWildcard},
	"accepts_reactions.*.moves":   {ConsentMove, ConsentWildcard},
	"accepts_reactions.*.creates": {ConsentCreate, ConsentWildcard},
	"accepts_reactions.*.sets":    {ConsentSet, ConsentWildcard},
	"readable_by_reactions":       {Readable},
	"offers":                      {Offer},
	"customer_fields":             {CustomerFields, CustomerFieldsNone, FieldAgentsCustomers},
	"own":                         {Own},
	"shared":                      {Shared},
	"placement_writable_by":       {PlacementAnyone, PlacementRoles, PlacementKernel},
	"start.in":                    {StartIn, StartInTop, StartLatest},
	"start.allowed": {StartWho, WhoStaff, WhoRole, WhoPrincipal, StartWhoField, StartWhoContainerCreator, StartWhoNobody,
		StartWhoCustomers, StartLatest},
	"start.older_versions": {StartOlder, StartOlderAll},
	"migrate.allowed":      {MigrateWho, WhoRole, WhoPrincipal},
	"readers":              {Readers, WhoCreator, WhoField, WhoRole},
}

// LeftOut are the keys no sentence reads, each with the reason.
var LeftOut = map[string]string{
	// Items mirrored from a workflow, Phase B: the sentence that reads the
	// mirror ("kept by the assistant, for the person it works for, which
	// sets its state and every field; no one else changes it") needs a new
	// part, and a new part needs a witness in witness_test.go, an existing
	// test. Until the owner agrees that edit, the keys are left out.
	"mirror.by":    "not read yet: its sentence waits for a witness (Phase B)",
	"mirror.state": "not read yet: its sentence waits for a witness (Phase B)",
	"mirror.owns":  "not read yet: its sentence waits for a witness (Phase B)",
	// Ask a person, step 3: who on the user's machine may ask. Its sentence
	// ("the assistant on its person's machine may create it, and withdraw
	// what it created") would need a new part and its witness; until then
	// the key is left out, as the mirror's are.
	"exchanged": "not read yet: its sentence waits for a part and a witness (Ask a person, step 3)",
	// Ask a person, step 4: which services may create the Type. Its
	// sentence would need a part and its witness, as exchanged's does.
	"services":          "not read yet: its sentence waits for a part and a witness (Ask a person, step 4)",
	"version":           "the reading's heading names it",
	"fields[].id":       "the field list at the top names it",
	"fields[].type":     "the field list at the top: a field's type is checked on every write, which is no rule of the Type's to read",
	"fields[].options":  "the field list at the top: an enum's options are checked on every write",
	"fields[].multiple": "the field list at the top: a field holding several values is checked on every write",
	"fields[].max":      "the field list at the top: the most values a field holds is checked on every write",
	"states[].id":       "a state's heading names it",
	"states[].category": "a label in the state's heading: it decides which views show the Item, not what the engine does to it",

	// Presentation hints (the Inbox for people, PR 1a): words for screens.
	// A label names its field, state or move beside the ID (the field list,
	// the state's heading, the move's sentence); none is a rule.
	"fields[].label":        "a name for people, shown beside the ID in the field list: it changes nothing the engine does",
	"fields[].help":         "help for people on a screen: it changes nothing the engine does",
	"states[].label":        "a name for people, shown in the state's heading beside the ID: it changes nothing the engine does",
	"states[].help":         "help for people on a screen: it changes nothing the engine does",
	"states[].due":          "which field a screen shows as the state's due time: it changes nothing the engine does; a timer or an SLA goal moves the Item",
	"transitions[].label":   "a name for people, starting the move's sentence: it changes nothing the engine does",
	"transitions[].help":    "help for people on a screen: it changes nothing the engine does",
	"transitions[].primary": "which move a screen offers first: it decides nothing about who may make it",
	"summary":               "which fields a screen shows under an Item's title: it changes nothing the engine does",
	// Item keys, step 2a: the sentence ("each is given a key, such as PAY,
	// when it is created, and what is created inside it is numbered from
	// it, PAY-1, PAY-2") would need a new part and its witness; until the
	// owner agrees that, the key is left out, as the mirror's are.
	"keyed": "not read yet: its sentence waits for a part and a witness (item keys)",
	// The Type's own (the Inbox, the look).
	"label": "a name for people, starting the reading's first sentence beside the ID: it changes nothing the engine does",
	"help":  "help for people on a screen: it changes nothing the engine does",
}
