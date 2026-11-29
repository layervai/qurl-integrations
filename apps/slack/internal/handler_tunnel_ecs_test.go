package internal

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRenderECSFargateTunnelInstructions(t *testing.T) {
	t.Parallel()
	args := testTunnelInstallArgs()
	args.LocalPort = 9090
	args.Environment = tunnelEnvECSFargate
	got := mustRenderECSFargateTunnelInstructions(t, args, testTunnelImageRef)

	for _, want := range []string{
		ecsFargateChecklistText,
		"desiredCount: 1",
		"dedicated EFS file system",
		"Do not replace a shared file system policy",
		"default file system policy permits anonymous",
		"Explicitly deny the task role mounts outside",
		"separate provisioning role",
		"non-essential qURL sidecar container",
		"Fargate's awsvpc network mode",
		ecsFargateRegionPlaceholderNote,
		"127.0.0.1:9090",
		"UID/GID `65532:65532`",
		`"readonlyRootFilesystem": true`,
		`"restartPolicy": {`,
		`"restartAttemptPeriod": 60`,
		"warm-start revision",
		"maximumPercent 100 and minimumHealthyPercent 0",
		"Store the enrollment token from the separate DM",
		"single-task application service and replacement downtime",
		"message intentionally does not contain the token",
		testTunnelImageRef,
		"Put share.yaml at the root of the qurl-config access point",
		testTunnelLocalPort9090Line,
		"crid: '" + testTunnelCRID + "'",
		"resource_id: '" + testTunnelResourceID + "'",
		"connector_routing_id: '" + testTunnelRoutingID + "'",
		"knock_resource_id: '" + testTunnelKnockID + "'",
		`"entryPoint": [`,
		`"/usr/local/bin/qurl"`,
		`"name": "QURL_ENDPOINT"`,
		`"value": "https://api.sandbox.example"`,
		`"user": "65532:65532"`,
		`"sourceVolume": "qurl-agent-state"`,
		`"sourceVolume": "qurl-config"`,
		`"sourceVolume": "qurl-bootstrap"`,
		`"readonlyRootFilesystem": true`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("ECS instructions missing %q:\n%s", want, got)
		}
	}
	for _, forbidden := range []string{testForbiddenSlackYAMLFence, testForbiddenSlackShellFence, testForbiddenResourceLabel, testTunnelAPIKey, "QURL_CONNECTOR_SLUG", "QURL_BOOTSTRAP_URL", "LAYERV_KNOCK_RESOURCE_ID", "QURL_API_KEY", "ghcr.io/layervai/qurl-connector", "/usr/local/bin/qurl-connector"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("ECS instructions leaked %q:\n%s", forbidden, got)
		}
	}
	if strings.Contains(got, `\u003c`) || strings.Contains(got, `\u003e`) {
		t.Fatalf("ECS instructions escaped placeholder angle brackets:\n%s", got)
	}
	if gotFenceCount := strings.Count(got, "```"); gotFenceCount != 6 {
		t.Fatalf("ECS instructions rendered %d code fences, want 6 for three independently copyable artifacts:\n%s", gotFenceCount, got)
	}

	containerJSON, err := renderECSSidecarContainerJSON(args, testTunnelImageRef)
	if err != nil {
		t.Fatalf("renderECSSidecarContainerJSON: %v", err)
	}
	var container ecsContainerDefinition
	if err := json.Unmarshal([]byte(containerJSON), &container); err != nil {
		t.Fatalf("ECS sidecar JSON did not parse: %v", err)
	}
	if container.Essential {
		t.Fatal("ECS sidecar Essential = true, want false so the tunnel does not take down the app task")
	}
	if container.RestartPolicy == nil || !container.RestartPolicy.Enabled || container.RestartPolicy.RestartAttemptPeriod != ecsRestartAttemptPeriodSeconds {
		t.Fatalf("ECS restart policy = %+v, want enabled with %ds attempt period", container.RestartPolicy, ecsRestartAttemptPeriodSeconds)
	}
	if container.User != ecsConnectorUser {
		t.Fatalf("ECS sidecar User = %q, want connector image UID/GID", container.User)
	}
	if !container.ReadonlyRootFilesystem {
		t.Fatal("ECS sidecar ReadonlyRootFilesystem = false, want true")
	}
	if got := container.LinuxParameters.Capabilities.Drop; len(got) != 1 || got[0] != testCapabilityAll {
		t.Fatalf("ECS sidecar capability drop = %v, want [ALL]", got)
	}
	if len(container.Secrets) != 0 || container.Image != testTunnelImageRef {
		t.Fatalf("ECS sidecar = %+v, want qurl image and no environment secret", container)
	}
	env := map[string]string{}
	for _, e := range container.Environment {
		env[e.Name] = e.Value
	}
	if got := env["QURL_ENDPOINT"]; got != "https://api.sandbox.example" {
		t.Fatalf("ECS QURL_ENDPOINT = %q", got)
	}
	if !ecsMountPointPresent(container.MountPoints, "qurl-bootstrap", "/run/secrets/qurl", true) {
		t.Fatalf("ECS mountPoints = %+v, want read-only enrollment-token mount", container.MountPoints)
	}
	if _, ok := env["LAYERV_KNOCK_RESOURCE_ID"]; ok {
		t.Fatal("ECS environment rendered the advanced knock-resource override")
	}
}

func TestECSFargateVolumesMatchSidecarMounts(t *testing.T) {
	t.Parallel()
	args := testTunnelInstallArgs()
	instructions := mustRenderECSFargateTunnelInstructions(t, args, testTunnelImageRef)
	storeAt := strings.Index(instructions, "Store the enrollment token")
	accessPointsAt := strings.Index(instructions, "Create three EFS access points")
	policyAt := strings.Index(instructions, "Attach a file system policy")
	if storeAt < 0 || accessPointsAt < 0 || policyAt < 0 || accessPointsAt > storeAt || policyAt > storeAt {
		t.Fatal("file creation precedes EFS access-point/policy provisioning")
	}
	// Parse the artifact actually delivered to Slack, not a separately built fixture.
	blocks := strings.Split(instructions, "```")
	var task struct {
		Volumes []struct {
			Name string `json:"name"`
			EFS  struct {
				FileSystemID      string `json:"fileSystemId"`
				RootDirectory     string `json:"rootDirectory"`
				TransitEncryption string `json:"transitEncryption"`
				Authorization     struct {
					AccessPointID string `json:"accessPointId"`
					IAM           string `json:"iam"`
				} `json:"authorizationConfig"`
			} `json:"efsVolumeConfiguration"`
		} `json:"volumes"`
	}
	if len(blocks) != 7 {
		t.Fatalf("artifact blocks = %d, want 7", len(blocks))
	}
	if err := json.Unmarshal([]byte(blocks[1]), &task); err != nil {
		t.Fatalf("task volumes JSON: %v", err)
	}
	var container ecsContainerDefinition
	if err := json.Unmarshal([]byte(blocks[5]), &container); err != nil {
		t.Fatalf("container JSON: %v", err)
	}
	if len(task.Volumes) != len(container.MountPoints) {
		t.Fatalf("volumes = %d, mounts = %d", len(task.Volumes), len(container.MountPoints))
	}
	seenNames, seenAccessPoints := map[string]bool{}, map[string]bool{}
	for _, volume := range task.Volumes {
		if seenNames[volume.Name] || seenAccessPoints[volume.EFS.Authorization.AccessPointID] {
			t.Fatalf("duplicate volume or shared access point: %+v", volume)
		}
		seenNames[volume.Name] = true
		seenAccessPoints[volume.EFS.Authorization.AccessPointID] = true
		if volume.EFS.FileSystemID != "<fs-id>" || volume.EFS.RootDirectory != "/" ||
			volume.EFS.TransitEncryption != "ENABLED" || volume.EFS.Authorization.IAM != "ENABLED" ||
			volume.EFS.Authorization.AccessPointID == "" {
			t.Fatalf("unsafe EFS volume contract: %+v", volume)
		}
	}
	for _, mount := range container.MountPoints {
		if !seenNames[mount.SourceVolume] {
			t.Fatalf("mount has no task volume: %+v", mount)
		}
		if mount.SourceVolume == "qurl-agent-state" && mount.ReadOnly {
			t.Fatalf("state mount is read-only: %+v", mount)
		}
		if mount.SourceVolume != "qurl-agent-state" && !mount.ReadOnly {
			t.Fatalf("config/bootstrap mount is writable: %+v", mount)
		}
	}
	for _, path := range []string{"/state", "/config", "/bootstrap"} {
		if !strings.Contains(instructions, "/qurl/"+args.Slug+path) {
			t.Fatalf("missing isolated access-point root %s", path)
		}
	}
}
