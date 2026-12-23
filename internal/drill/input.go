package drill

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Decode only the fields used to build edges. In particular, no secret
// payload, source URL, Helm values, or provider configuration enters a report.
type reference struct {
	Kind      string
	Namespace string
	Name      string
	Optional  bool
	ReadyExpr string `yaml:"readyExpr"`
}

type SourceOptions struct {
	SecretRef      *reference `yaml:"secretRef"`
	CertSecretRef  *reference `yaml:"certSecretRef"`
	ProxySecretRef *reference `yaml:"proxySecretRef"`
	SourceRef      *reference `yaml:"sourceRef"`
	Verify         *struct {
		SecretRef *reference `yaml:"secretRef"`
	}
	Provider       yaml.Node
	ServiceAccount string `yaml:"serviceAccountName"`
}

type spec struct {
	SourceOptions `yaml:",inline"`
	Suspend       bool
	DependsOn     []reference `yaml:"dependsOn"`
	Wait          bool
	HealthChecks  []reference `yaml:"healthChecks"`
	KubeConfig    *struct{}   `yaml:"kubeConfig"`
	PostBuild     struct {
		SubstituteFrom []reference `yaml:"substituteFrom"`
	} `yaml:"postBuild"`
	Decryption *struct {
		Provider       string
		ServiceAccount string     `yaml:"serviceAccountName"`
		SecretRef      *reference `yaml:"secretRef"`
	}
	ValuesFrom []reference `yaml:"valuesFrom"`
	ChartRef   *reference  `yaml:"chartRef"`
	Chart      *struct {
		Kind string
		Spec SourceOptions
	}
	SecretStoreRef *reference `yaml:"secretStoreRef"`
	Target         struct {
		Name           string
		CreationPolicy string `yaml:"creationPolicy"`
	}
	Data     []externalEntry
	DataFrom []externalEntry `yaml:"dataFrom"`
}

type externalEntry struct {
	SourceRef *struct{} `yaml:"sourceRef"`
}

type object struct {
	Kind       string
	Metadata   struct{ Name, Namespace string }
	Spec       spec
	SOPS       *struct{} `yaml:"sops"`
	id, origin string
}

var groups = map[string]string{
	"Secret": "", "ConfigMap": "",
	"Kustomization":      "kustomize.toolkit.fluxcd.io",
	"HelmRelease":        "helm.toolkit.fluxcd.io",
	"GitRepository":      "source.toolkit.fluxcd.io",
	"OCIRepository":      "source.toolkit.fluxcd.io",
	"HelmRepository":     "source.toolkit.fluxcd.io",
	"HelmChart":          "source.toolkit.fluxcd.io",
	"Bucket":             "source.toolkit.fluxcd.io",
	"ExternalSecret":     "external-secrets.io",
	"SecretStore":        "external-secrets.io",
	"ClusterSecretStore": "external-secrets.io",
}
var namePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
var nsPattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

func validName(name string) bool {
	return len(name) <= 253 && namePattern.MatchString(name) && !strings.Contains(name, "..")
}
func validNamespace(ns string) bool { return len(ns) <= 63 && nsPattern.MatchString(ns) }

type inventory struct {
	objects map[string]object
	ignored int
}

// Analyze reads a multi-document stream, a file, or a flat directory of
// rendered files. A raw repository is not a single cluster inventory.
func Analyze(path string, stdin io.Reader, opts Options) (Report, error) {
	inv := inventory{objects: map[string]object{}}
	if path == "-" {
		if err := inv.read(stdin, "stdin"); err != nil {
			return Report{}, err
		}
	} else {
		info, err := os.Lstat(path)
		if err != nil {
			return Report{}, errors.New("cannot inspect input path")
		}
		if info.IsDir() {
			items, err := os.ReadDir(path)
			if err != nil {
				return Report{}, errors.New("cannot read input directory")
			}
			for _, item := range items {
				if strings.HasPrefix(item.Name(), ".") {
					continue
				}
				if item.IsDir() {
					return Report{}, errors.New("nested directory detected: supply a flat, rendered inventory for one cluster")
				}
				if !slices.Contains([]string{".yaml", ".yml", ".json"}, strings.ToLower(filepath.Ext(item.Name()))) {
					continue
				}
				if err := inv.file(filepath.Join(path, item.Name())); err != nil {
					return Report{}, err
				}
			}
		} else if err := inv.file(path); err != nil {
			return Report{}, err
		}
	}
	if len(inv.objects) == 0 {
		return Report{}, errors.New("no supported resources found: supply rendered Flux manifests for one cluster")
	}
	return inv.model(opts)
}

func (inv *inventory) file(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("input must be a regular file, without symbolic links")
	}
	f, err := os.Open(path)
	if err != nil {
		return errors.New("cannot open manifest file")
	}
	defer f.Close()
	return inv.read(f, filepath.Base(path))
}

func (inv *inventory) read(reader io.Reader, label string) error {
	d := yaml.NewDecoder(reader)
	for i := 1; ; i++ {
		var doc yaml.Node
		err := d.Decode(&doc)
		if err == io.EOF {
			return nil
		}
		origin := fmt.Sprintf("%s#%d", label, i)
		// Decoder diagnostics may quote values. Only expose the input
		// location and a fixed diagnostic, including for malformed YAML.
		if err != nil {
			return fmt.Errorf("%q: invalid YAML", origin)
		}
		if len(doc.Content) == 0 || doc.Content[0].ShortTag() == "!!null" {
			continue
		}
		var header struct {
			Kind       string
			APIVersion string `yaml:"apiVersion"`
		}
		if err := doc.Decode(&header); err != nil || header.Kind == "" || header.APIVersion == "" {
			return fmt.Errorf("%q: expected a Kubernetes object with kind and apiVersion", origin)
		}
		group, version, hasGroup := strings.Cut(header.APIVersion, "/")
		if !hasGroup {
			group, version = "", header.APIVersion
		}
		if group == "kustomize.config.k8s.io" || header.Kind == "List" {
			return fmt.Errorf("%q: render Kustomize inputs and expand lists into individual documents first", origin)
		}
		want, known := groups[header.Kind]
		if !known {
			inv.ignored++
			continue
		}
		if group != want || version == "" || !strings.HasPrefix(version, "v") {
			return fmt.Errorf("%q: unsupported apiVersion for %s", origin, header.Kind)
		}
		var obj object
		if err := doc.Decode(&obj); err != nil {
			return fmt.Errorf("%q: invalid field type or duplicate key", origin)
		}
		ns, name := obj.Metadata.Namespace, obj.Metadata.Name
		if !validName(name) {
			return fmt.Errorf("%q: expected a concrete metadata.name", origin)
		}
		if obj.Kind == "ClusterSecretStore" {
			if ns != "" {
				return fmt.Errorf("%q: ClusterSecretStore must be cluster-scoped", origin)
			}
			obj.id = obj.Kind + "/" + name
		} else {
			if !validNamespace(ns) {
				return fmt.Errorf("%q: set metadata.namespace explicitly on namespaced resources", origin)
			}
			obj.id = obj.Kind + "/" + ns + "/" + name
		}
		if old, exists := inv.objects[obj.id]; exists {
			return fmt.Errorf("%q: duplicate resource %s already present at %q", origin, obj.id, old.origin)
		}
		obj.origin = origin
		inv.objects[obj.id] = obj
	}
}
