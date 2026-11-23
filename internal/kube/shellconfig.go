package kube

import (
	"path/filepath"

	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

// WriteContextOverride writes to file a kubeconfig meant to go *first* in a
// KUBECONFIG list in front of kubeconfig. It only sets current-context and,
// when namespace isn't empty, a copy of that context with namespace as its
// default. kubectl and helm take each value from the first file that sets
// it, so the cluster and user entries (the credentials) stay in the user's
// files and nothing secret is copied. It returns the context it pinned ("" if
// none could be resolved, in which case nothing is written).
func WriteContextOverride(file, kubeconfig, context, namespace string) (string, error) {
	rules := &clientcmd.ClientConfigLoadingRules{Precedence: filepath.SplitList(kubeconfig)}
	raw, err := rules.Load()
	if err != nil {
		return "", err
	}
	if context == "" {
		context = raw.CurrentContext
	}
	if context == "" {
		return "", nil
	}
	out := clientcmdapi.NewConfig()
	out.CurrentContext = context
	if c, ok := raw.Contexts[context]; ok && namespace != "" {
		out.Contexts[context] = &clientcmdapi.Context{Cluster: c.Cluster, AuthInfo: c.AuthInfo, Namespace: namespace}
	}
	return context, clientcmd.WriteToFile(*out, file)
}
