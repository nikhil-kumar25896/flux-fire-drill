package drill

import (
	"slices"
	"strings"
)

const (
	sopsUnknown   = "SOPS uses an unverified controller identity"
	irsaUnknown   = "AWS KMS access via controller IRSA is declared but unverified"
	missingInput  = "no declaration or producer in the supplied inventory"
	sourceUnknown = "source identity requires runtime verification"
)

// Group shared identity checks once per inventory. Keep individual object
// references separate, even when two missing prerequisites have the same type.
func groupFindings(nodes []Node) []FindingGroup {
	list := []FindingGroup{}
	byKey := map[string]int{}
	for _, n := range nodes {
		for _, issue := range n.issues {
			title, detail, action := n.ID, issue, "Review the referenced input and the provisioning order."
			key := n.ID + "/" + issue
			switch issue {
			case sopsUnknown, irsaUnknown:
				key = issue
				title = "SOPS decryption identity"
				action = "Check the controller identity and key access for each encrypted source. On EKS, verify the service account role, trust and KMS grants."
			case sourceUnknown:
				title = "Source authentication"
				action = "Verify the source controller identity can fetch this artifact during bootstrap."
			case missingInput:
				if strings.HasPrefix(n.ID, "Secret/") {
					title = "Secret prerequisite"
					detail = "No producer is visible in this input. Sensitive declarations may have been excluded."
					action = "Check how this Secret is supplied before its first consumer starts. Do not put its value in a report."
				}
			case "external provisioning declared but unverified":
				title = "External Secret prerequisite"
				action = "Confirm the named provisioner runs first and supplies the expected namespace and keys."
			}
			pos, ok := byKey[key]
			if !ok {
				pos = len(list)
				list = append(list, FindingGroup{Title: title, Detail: detail, Action: action})
				byKey[key] = pos
			}
			list[pos].Members = append(list[pos].Members, n.ID)
		}
	}
	slices.SortStableFunc(list, func(a, b FindingGroup) int { return len(b.Members) - len(a.Members) })
	return list
}
