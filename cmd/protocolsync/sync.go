package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	protocolModule = "github.com/FireflyTang/codex-remote-protocol"
	lockFilename   = "codex-remote-protocol.lock.json"
	generatedPath  = "web/src/protocol/schema.generated.js"
)

type protocolLock struct {
	Module               string `json:"module"`
	ReleaseVersion       string `json:"releaseVersion"`
	SourceCommit         string `json:"sourceCommit"`
	DescriptorSHA256     string `json:"descriptorSha256"`
	WireVersion          string `json:"wireVersion"`
	WebsocketSubprotocol string `json:"websocketSubprotocol"`
}

type moduleInfo struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Dir     string `json:"Dir"`
}

type downloadInfo struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Dir     string `json:"Dir"`
	Origin  struct {
		Hash string `json:"Hash"`
		Ref  string `json:"Ref"`
	} `json:"Origin"`
}

type releaseManifest struct {
	Version   string `json:"version"`
	SourceRef string `json:"sourceRef"`
	Schema    struct {
		DescriptorPath   string `json:"descriptorPath"`
		DescriptorSHA256 string `json:"descriptorSha256"`
	} `json:"schema"`
}

type generatedSchema struct {
	Metadata schemaMetadata           `json:"metadata"`
	Root     string                   `json:"root"`
	Messages map[string]messageSchema `json:"messages"`
	Enums    map[string][]string      `json:"enums"`
}

type schemaMetadata struct {
	Module               string `json:"module"`
	ReleaseVersion       string `json:"releaseVersion"`
	SourceCommit         string `json:"sourceCommit"`
	DescriptorSHA256     string `json:"descriptorSha256"`
	WireVersion          string `json:"wireVersion"`
	WebsocketSubprotocol string `json:"websocketSubprotocol"`
}

type messageSchema struct {
	Fields map[string]fieldSchema `json:"fields"`
	Oneofs []oneofSchema          `json:"oneofs,omitempty"`
}

type oneofSchema struct {
	Name   string   `json:"name"`
	Fields []string `json:"fields"`
}

type fieldSchema struct {
	ProtoName string     `json:"protoName"`
	Repeated  bool       `json:"repeated,omitempty"`
	Type      typeSchema `json:"type"`
}

type typeSchema struct {
	Kind      string      `json:"kind"`
	Scalar    string      `json:"scalar,omitempty"`
	Ref       string      `json:"ref,omitempty"`
	KeyScalar string      `json:"keyScalar,omitempty"`
	Value     *typeSchema `json:"value,omitempty"`
}

func run(write bool) error {
	repo, err := findRepoRoot()
	if err != nil {
		return err
	}
	lock, err := readLock(filepath.Join(repo, lockFilename))
	if err != nil {
		return err
	}
	metadata, err := verifyProvenance(repo, lock)
	if err != nil {
		return err
	}
	schema, err := schemaFromDescriptors(metadata)
	if err != nil {
		return err
	}
	rendered, err := renderSchema(schema)
	if err != nil {
		return err
	}
	target := filepath.Join(repo, generatedPath)
	if write {
		if err := os.WriteFile(target, rendered, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", generatedPath, err)
		}
		return nil
	}
	actual, err := os.ReadFile(target)
	if err != nil {
		return fmt.Errorf("read generated schema %s: %w; run protocolsync -write", generatedPath, err)
	}
	return compareGenerated(actual, rendered)
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			if _, err := os.Stat(filepath.Join(dir, lockFilename)); err == nil {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("could not find repository root containing go.mod and %s", lockFilename)
		}
		dir = parent
	}
}

func readLock(path string) (protocolLock, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return protocolLock{}, fmt.Errorf("read protocol lock: %w", err)
	}
	var lock protocolLock
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&lock); err != nil {
		return protocolLock{}, fmt.Errorf("decode protocol lock: %w", err)
	}
	if lock.Module != protocolModule {
		return protocolLock{}, fmt.Errorf("lock module %q does not match generator module %q", lock.Module, protocolModule)
	}
	values := map[string]string{
		"releaseVersion": lock.ReleaseVersion, "sourceCommit": lock.SourceCommit,
		"descriptorSha256": lock.DescriptorSHA256, "wireVersion": lock.WireVersion,
		"websocketSubprotocol": lock.WebsocketSubprotocol,
	}
	for name, value := range values {
		if strings.TrimSpace(value) == "" {
			return protocolLock{}, fmt.Errorf("protocol lock field %s is empty", name)
		}
	}
	return lock, nil
}

func verifyProvenance(repo string, lock protocolLock) (schemaMetadata, error) {
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	listedRaw, err := commandOutput(repo, goBin, "list", "-m", "-json", lock.Module)
	if err != nil {
		return schemaMetadata{}, fmt.Errorf("go list protocol module: %w", err)
	}
	var listed moduleInfo
	if err := json.Unmarshal(listedRaw, &listed); err != nil {
		return schemaMetadata{}, fmt.Errorf("decode go list module output: %w", err)
	}
	if listed.Path != lock.Module || listed.Version != lock.ReleaseVersion {
		return schemaMetadata{}, fmt.Errorf("go list resolved %s %s, lock requires %s %s", listed.Path, listed.Version, lock.Module, lock.ReleaseVersion)
	}
	downloadRaw, err := commandOutput(repo, goBin, "mod", "download", "-json", lock.Module+"@"+lock.ReleaseVersion)
	if err != nil {
		return schemaMetadata{}, fmt.Errorf("download protocol module metadata: %w", err)
	}
	var downloaded downloadInfo
	if err := json.Unmarshal(downloadRaw, &downloaded); err != nil {
		return schemaMetadata{}, fmt.Errorf("decode module download metadata: %w", err)
	}
	moduleDir := listed.Dir
	if moduleDir == "" {
		moduleDir = downloaded.Dir
	}
	if moduleDir == "" {
		return schemaMetadata{}, errors.New("protocol module has no resolved module directory")
	}
	if downloaded.Origin.Hash == "" || downloaded.Origin.Hash != lock.SourceCommit {
		return schemaMetadata{}, fmt.Errorf("module source commit %q does not match lock %q", downloaded.Origin.Hash, lock.SourceCommit)
	}
	versionData, err := os.ReadFile(filepath.Join(moduleDir, "VERSION"))
	if err != nil {
		return schemaMetadata{}, fmt.Errorf("read external VERSION: %w", err)
	}
	if version := strings.TrimSpace(string(versionData)); version != lock.ReleaseVersion {
		return schemaMetadata{}, fmt.Errorf("external VERSION %q does not match lock %q", version, lock.ReleaseVersion)
	}
	manifestData, err := os.ReadFile(filepath.Join(moduleDir, "release-manifest.json"))
	if err != nil {
		return schemaMetadata{}, fmt.Errorf("read external release-manifest.json: %w", err)
	}
	var manifest releaseManifest
	if err := json.Unmarshal(manifestData, &manifest); err != nil {
		return schemaMetadata{}, fmt.Errorf("decode external release manifest: %w", err)
	}
	if manifest.Version != lock.ReleaseVersion || manifest.SourceRef != lock.ReleaseVersion {
		return schemaMetadata{}, fmt.Errorf("release manifest version/sourceRef %q/%q do not match lock release %q", manifest.Version, manifest.SourceRef, lock.ReleaseVersion)
	}
	if lock.WireVersion != strings.TrimPrefix(lock.ReleaseVersion, "v") {
		return schemaMetadata{}, fmt.Errorf("lock wire version %q does not match exact release protocol version %q", lock.WireVersion, lock.ReleaseVersion)
	}
	if manifest.Schema.DescriptorSHA256 != lock.DescriptorSHA256 {
		return schemaMetadata{}, fmt.Errorf("release manifest descriptor SHA-256 %q does not match lock %q", manifest.Schema.DescriptorSHA256, lock.DescriptorSHA256)
	}
	descriptorPath := filepath.Clean(manifest.Schema.DescriptorPath)
	if descriptorPath == "." || filepath.IsAbs(descriptorPath) || strings.HasPrefix(descriptorPath, ".."+string(filepath.Separator)) {
		return schemaMetadata{}, fmt.Errorf("release manifest descriptor path %q is unsafe", manifest.Schema.DescriptorPath)
	}
	descriptor, err := os.ReadFile(filepath.Join(moduleDir, descriptorPath))
	if err != nil {
		return schemaMetadata{}, fmt.Errorf("read external descriptor: %w", err)
	}
	sum := sha256.Sum256(descriptor)
	actualSHA := hex.EncodeToString(sum[:])
	if actualSHA != lock.DescriptorSHA256 {
		return schemaMetadata{}, fmt.Errorf("actual descriptor SHA-256 %q does not match lock %q", actualSHA, lock.DescriptorSHA256)
	}
	return schemaMetadata{
		Module: lock.Module, ReleaseVersion: lock.ReleaseVersion, SourceCommit: lock.SourceCommit,
		DescriptorSHA256: actualSHA, WireVersion: lock.WireVersion,
		WebsocketSubprotocol: lock.WebsocketSubprotocol,
	}, nil
}

func commandOutput(dir, name string, args ...string) ([]byte, error) {
	command := exec.Command(name, args...)
	command.Dir = dir
	output, err := command.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", strings.TrimSpace(string(output)), err)
	}
	return output, nil
}

func schemaFromDescriptors(metadata schemaMetadata) (generatedSchema, error) {
	root := remotev1.File_codex_remote_v1_transport_proto.Messages().ByName("Frame")
	if root == nil {
		return generatedSchema{}, errors.New("external generated descriptor does not contain codex.remote.v1.Frame")
	}
	schema := generatedSchema{
		Metadata: metadata, Root: string(root.FullName()),
		Messages: map[string]messageSchema{}, Enums: map[string][]string{},
	}
	visitMessage(root, &schema)
	return schema, nil
}

func visitMessage(message protoreflect.MessageDescriptor, schema *generatedSchema) {
	name := string(message.FullName())
	if _, exists := schema.Messages[name]; exists {
		return
	}
	result := messageSchema{Fields: map[string]fieldSchema{}}
	schema.Messages[name] = result
	fields := message.Fields()
	for index := 0; index < fields.Len(); index++ {
		field := fields.Get(index)
		result.Fields[field.JSONName()] = fieldSchema{
			ProtoName: string(field.Name()), Repeated: field.Cardinality() == protoreflect.Repeated && !field.IsMap(),
			Type: descriptorType(field),
		}
		visitFieldType(field, schema)
	}
	oneofs := message.Oneofs()
	for index := 0; index < oneofs.Len(); index++ {
		oneof := oneofs.Get(index)
		if oneof.IsSynthetic() {
			continue
		}
		entry := oneofSchema{Name: string(oneof.Name())}
		members := oneof.Fields()
		for member := 0; member < members.Len(); member++ {
			entry.Fields = append(entry.Fields, members.Get(member).JSONName())
		}
		result.Oneofs = append(result.Oneofs, entry)
	}
	sort.Slice(result.Oneofs, func(i, j int) bool { return result.Oneofs[i].Name < result.Oneofs[j].Name })
	schema.Messages[name] = result
}

func visitFieldType(field protoreflect.FieldDescriptor, schema *generatedSchema) {
	if field.IsMap() {
		value := field.MapValue()
		if value.Message() != nil {
			visitMessage(value.Message(), schema)
		}
		if value.Enum() != nil {
			visitEnum(value.Enum(), schema)
		}
		return
	}
	if field.Message() != nil {
		visitMessage(field.Message(), schema)
	}
	if field.Enum() != nil {
		visitEnum(field.Enum(), schema)
	}
}

func visitEnum(enum protoreflect.EnumDescriptor, schema *generatedSchema) {
	name := string(enum.FullName())
	if _, exists := schema.Enums[name]; exists {
		return
	}
	values := enum.Values()
	names := make([]string, 0, values.Len())
	for index := 0; index < values.Len(); index++ {
		names = append(names, string(values.Get(index).Name()))
	}
	schema.Enums[name] = names
}

func descriptorType(field protoreflect.FieldDescriptor) typeSchema {
	if field.IsMap() {
		value := descriptorElementType(field.MapValue())
		return typeSchema{Kind: "map", KeyScalar: scalarKind(field.MapKey().Kind()), Value: &value}
	}
	return descriptorElementType(field)
}

func descriptorElementType(field protoreflect.FieldDescriptor) typeSchema {
	if field.Message() != nil {
		return typeSchema{Kind: "message", Ref: string(field.Message().FullName())}
	}
	if field.Enum() != nil {
		return typeSchema{Kind: "enum", Ref: string(field.Enum().FullName())}
	}
	return typeSchema{Kind: "scalar", Scalar: scalarKind(field.Kind())}
}

func scalarKind(kind protoreflect.Kind) string {
	switch kind {
	case protoreflect.StringKind:
		return "string"
	case protoreflect.BoolKind:
		return "bool"
	case protoreflect.BytesKind:
		return "bytes"
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return "int32"
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return "uint32"
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return "int64"
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return "uint64"
	case protoreflect.FloatKind:
		return "float"
	case protoreflect.DoubleKind:
		return "double"
	default:
		return kind.String()
	}
}

func renderSchema(schema generatedSchema) ([]byte, error) {
	data, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal generated schema: %w", err)
	}
	var output bytes.Buffer
	output.WriteString("// Code generated by cmd/protocolsync. DO NOT EDIT.\n")
	output.WriteString("export const protocolSchema = ")
	output.Write(data)
	output.WriteString(";\n")
	return output.Bytes(), nil
}

func compareGenerated(actual, expected []byte) error {
	if bytes.Equal(actual, expected) {
		return nil
	}
	return fmt.Errorf("%s is stale or does not match the locked external descriptor; run protocolsync -write", generatedPath)
}
