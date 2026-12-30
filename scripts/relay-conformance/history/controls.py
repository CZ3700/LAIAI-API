"""Positive business controls for the two pinned kernels. Never use as the unmodified replay."""
import hashlib
from pathlib import Path
import re
import subprocess

DIFF = Path(__file__).with_name("fixtures.diff")
SHA = "594c0e8299f6b792bc468d9fba6c2afa42bbc602456784a319753a38d9f59705"
CASES = {
    "TestAnthropicReasoningContent": "separate-blocks",
    "TestAnthropicThinkingSignatureAndRedactedRoundtrip": "complete-blocks",
    "TestBedrockPipeSSE": "valid-event-frame",
    "TestBedrockStreamException": "valid-exception-frame",
    "TestPipeSSEReadErrorReturnsUpstreamError": "complete-event-before-error",
    "TestPipeSSEStreamsSentinelAsContent": "complete-blocks",
    "TestReplicateFinalizeB64": "decodable-png",
    "TestRequestRedirectReplicateMediaSplit": "decodable-png",
    "TestAssetConvertAndUpstreamRelayE2E": "unique-job-id",
    "TestAudioSpeechBilling": "audio-bytes",
    "TestCascadeSuperResolutionLifecycleAndRefund": "matching-job-id",
    "TestChatNClampedInForwardedBody": "matching-choices",
    "TestDocsAPIFullModelSmokeMatrix": "complete-matrix-fixtures",
    "TestEmbeddingsBillingFlow": "matching-vectors",
    "TestImageEditsBillingByCount": "png-and-urls",
    "TestImageEditsHeaderOverrideMultipartProtected": "png-and-urls",
    "TestPartialUsageCompletionEstimated": "absent-completion-usage",
    "TestPostgresDocsAPISmokeMatrix": "complete-matrix-fixtures",
    "TestResponsesInboundIngressConversion": "function-only",
    "TestRoutingGroupsAutoCrossProtocolFailoverSyncAndVideo": "explicit-decline",
    "TestSeedAudio15MigrationProbeGatewayAndBackfill": "audio-bytes",
    "TestTaskCredentialPinnedAcrossPoll": "unique-job-id",
    "TestSubmitAssetFailoverReconversionAndCache": "explicit-decline",
    "TestTaskHeaderIsolationMediaHandlers": "complete-channel-identity",
}


def select(tests):
    selected = {k: v for k, v in tests.items() if k.split(":", 1)[1] in CASES}
    if len(selected) != 24 or {k.split(":", 1)[1] for k in selected} != CASES.keys():
        raise RuntimeError("historical controls missing or ambiguous")
    return selected


def touched():
    data = DIFF.read_bytes()
    if hashlib.sha256(data).hexdigest() != SHA:
        raise RuntimeError("fixture patch changed")
    names = re.findall(r"^--- a/(core/internal/(?:relay|server|task)/\w+_test\.go)\n\+\+\+ b/\1$", data.decode(), re.M)
    if len(names) != 22 or len(set(names)) != 22:
        raise RuntimeError("unexpected control files")
    return names


def prepare(folder, old, env):
    # The same test-only patch goes to a fresh temporary copy for each arm.
    root = folder / "valid"
    changed = {}
    for name in touched():
        dest = root / name
        dest.parent.mkdir(exist_ok=True, parents=True)
        dest.write_bytes(old[name].read_bytes())
        changed[name] = dest
    subprocess.run(["git", "apply", "--unidiff-zero", "--whitespace=error", str(DIFF)],
                   cwd=root, env=env, check=True)
    return changed


def label(result):
    for row in result["rows"]:
        row.update(scenario=CASES[row["test"]], support="valid-input-control")
    result["controls_passed"] = result.pop("unchanged")
    return result
