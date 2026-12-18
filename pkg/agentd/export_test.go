package agentd

// CloseOutcome exposes closeOutcome to the external tests.
var CloseOutcome = closeOutcome

// BrowserFormFrame exposes browserFormFrame to the external tests.
var BrowserFormFrame = browserFormFrame

// DesktopRunAction and DesktopRunImage expose a computer-use run's member
// mapping and screenshot scaling to the external tests.
var (
	DesktopRunAction = desktopRunAction
	DesktopRunImage  = desktopRunImage
)
