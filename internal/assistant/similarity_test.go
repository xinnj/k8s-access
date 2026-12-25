package assistant

import "testing"

func TestCommandSimilarityKey(t *testing.T) {
	policy := CommandPolicy{AllowPodExec: true}
	cases := []struct{ command, want string }{
		{"kubectl delete pod a -n default", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete pod b -n default", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete pods/a --namespace=default", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete pod a -ndefault", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete pod a --namespace default", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete pod a -n=default", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete -n default pod a", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete -l app=x", "cmd:kubectl|delete||default"},
		{"kubectl delete deployment a -n default", "cmd:kubectl|delete|deployment|default"},
		{"kubectl delete widget a", "cmd:kubectl|delete|widget|default"},
		{"kubectl -n prod rollout restart deployment/web", "cmd:kubectl|rollout restart|deployment|prod"},
		{"kubectl rollout restart deploy/web", "cmd:kubectl|rollout restart|deployment|default"},
		{"kubectl scale --replicas 3 deployment/web", "cmd:kubectl|scale|deployment|default"},
		{"kubectl scale --replicas 0 deployment/web", "cmd:kubectl|scale|deployment|default"},
		{"kubectl set image deployment/web c=img", "cmd:kubectl|set image|deployment|default"},
		{"kubectl create secret generic x --from-literal=a=b", "cmd:kubectl|create|secret|default"},
		{"kubectl label pod web-0 a=b", "cmd:kubectl|label|pod|default"},
		{"kubectl annotate svc/x y=z", "cmd:kubectl|annotate|service|default"},
		{`kubectl patch deployment/web -p '{"spec":{}}'`, "cmd:kubectl|patch|deployment|default"},
		{"kubectl apply -f deploy.yaml", "cmd:kubectl|apply|file:deploy.yaml|default"},
		{"kubectl apply -f ./deploy.yaml", "cmd:kubectl|apply|file:deploy.yaml|default"},
		{"kubectl apply -f other.yaml", "cmd:kubectl|apply|file:other.yaml|default"},
		{"kubectl delete pods --all -A", "cmd:kubectl|delete|pod|*"},
		{"kubectl delete pods --all-namespaces=true", "cmd:kubectl|delete|pod|*"},
		{"kubectl delete pods -A=true", "cmd:kubectl|delete|pod|*"},
		{"kubectl delete pods --all-namespaces=false", "cmd:kubectl|delete|pod|default"},
		{"kubectl delete pods -A=false", "cmd:kubectl|delete|pod|default"},
		{"kubectl apply --filename deploy.yaml", "cmd:kubectl|apply|file:deploy.yaml|default"},
		{"kubectl apply -f=deploy.yaml", "cmd:kubectl|apply|file:deploy.yaml|default"},
		{"kubectl apply -fdeploy.yaml", "cmd:kubectl|apply|file:deploy.yaml|default"},
		{"kubectl delete -v 6 widget a", "cmd:kubectl|delete|widget|default"},
		{"kubectl rollout --request-timeout 5s restart deploy/web", "cmd:kubectl|rollout restart|deployment|default"},
		{"kubectl delete --", "cmd:kubectl|delete||default"},
		{"kubectl delete -n", "cmd:kubectl|delete||default"},
		{"kubectl exec -n next redis-master-0 -- redis-cli ping", "cmd:kubectl|exec|redis-master-0|next"},
		{"kubectl exec -n next other-pod -- id", "cmd:kubectl|exec|other-pod|next"},
		{"kubectl exec -n next redis-master-0 -- sh -n other", "cmd:kubectl|exec|redis-master-0|next"},
		{"kubectl attach -n next redis-master-0", "cmd:kubectl|attach|redis-master-0|next"},
		{"helm upgrade web ./chart -n prod", "cmd:helm|upgrade|web|prod"},
		{"helm upgrade --set image.tag=v2 web ./chart -n prod", "cmd:helm|upgrade|web|prod"},
		{"helm upgrade --install --set image.tag=v2 web ./chart -n prod", "cmd:helm|upgrade|web|prod"},
		{"helm upgrade --values values.yaml --description d web ./chart", "cmd:helm|upgrade|web|default"},
		{"helm upgrade --set-string key=val --set-file f=x web ./chart", "cmd:helm|upgrade|web|default"},
		{"helm upgrade other ./chart -n prod", "cmd:helm|upgrade|other|prod"},
		{"helm --namespace prod rollback web 1", "cmd:helm|rollback|web|prod"},
	}
	for _, tc := range cases {
		parsed, err := ParseCommandWithPolicy(tc.command, policy)
		if err != nil {
			t.Fatalf("ParseCommandWithPolicy(%q): %v", tc.command, err)
		}
		if parsed.SimilarityKey != tc.want {
			t.Errorf("%q key = %q, want %q", tc.command, parsed.SimilarityKey, tc.want)
		}
	}
}

func TestReadOnlyCommandHasNoSimilarityKey(t *testing.T) {
	parsed, err := ParseCommand("kubectl get pods -n default")
	if err != nil {
		t.Fatalf("ParseCommand: %v", err)
	}
	if parsed.SimilarityKey != "" {
		t.Fatalf("read-only key = %q, want empty", parsed.SimilarityKey)
	}
}

func TestMCPSimilarityKey(t *testing.T) {
	if got := MCPSimilarityKey("support", "ask_agent"); got != "mcp|support|ask_agent" {
		t.Fatalf("MCPSimilarityKey = %q", got)
	}
}

// Odd argv shapes must never panic while the key is computed (Review Focus 4).
func TestSimilarityKeyOddArgvDoesNotPanic(t *testing.T) {
	policy := CommandPolicy{AllowPodExec: true}
	for _, command := range []string{
		"kubectl delete --",
		"kubectl delete -n",
		"kubectl delete -f",
		"kubectl delete -l",
		"kubectl exec -n",
		"kubectl rollout restart",
		"kubectl set image",
		"helm upgrade",
		"helm upgrade -n",
		"kubectl --namespace",
		"kubectl delete --namespace=",
	} {
		command := command
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("%q panicked: %v", command, r)
				}
			}()
			_, _ = ParseCommandWithPolicy(command, policy)
		}()
	}
}
