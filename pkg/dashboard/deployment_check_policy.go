package dashboard

type DeploymentCheckPolicyView struct {
	Checks   string
	Revision int64
	CSRF     string
	Error    string
}
