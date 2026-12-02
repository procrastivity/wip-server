<?php

/**
 * Wip conformance provisioner (setup-and-evidence.md §2.2, §3.1).
 *
 * Scenario-driven replacement for tests/Support/exchange-fixture.php,
 * owned by the fixtures repo and targeting ANY wip-cloud checkout via
 * WIP_CONFORMANCE_CLOUD_PATH. It bootstraps the target app's own classes
 * (CreateNewUser + markEmailAsVerified + Organization/organization_user/
 * repos models) and NEVER calls the public /api/* surface under test.
 *
 * Usage:
 *   php provision.php provision <scenario.json>
 *   php provision.php mutate   <mutation.json>
 *
 * Environment: the adapter supplies APP_ENV=testing, DB_*, and
 * WIP_CONFORMANCE_CLOUD_PATH. The script self-guards on APP_ENV=testing
 * and a wip_conformance_* database-name prefix (the
 * exchange-fixture.php:18-20 pattern) — it refuses anything else.
 */

use App\Actions\Fortify\CreateNewUser;
use App\Models\Organization;
use App\Models\Repo;
use App\Models\User;
use Illuminate\Contracts\Console\Kernel;
use Illuminate\Support\Facades\DB;
use Illuminate\Support\Facades\Hash;
use Illuminate\Support\Facades\Notification;
use Illuminate\Support\Facades\Storage;
use Illuminate\Support\Str;

$mode = $argv[1] ?? '';
$payloadPath = $argv[2] ?? '';
$cloudPath = (string) getenv('WIP_CONFORMANCE_CLOUD_PATH');

if ($cloudPath === '' || ! is_file($cloudPath.'/vendor/autoload.php')) {
    fwrite(STDERR, "WIP_CONFORMANCE_CLOUD_PATH must point at a composer-installed wip-cloud checkout.\n");
    exit(2);
}
if ($payloadPath === '' || ! is_file($payloadPath)) {
    fwrite(STDERR, "payload file required.\n");
    exit(2);
}

require $cloudPath.'/vendor/autoload.php';
$app = require $cloudPath.'/bootstrap/app.php';
$app->make(Kernel::class)->bootstrap();

$database = (string) config('database.connections.pgsql.database');
if ($app->environment() !== 'testing' || ! str_starts_with($database, 'wip_conformance_')) {
    fwrite(STDERR, "Only disposable conformance databases are permitted (APP_ENV=testing + wip_conformance_* prefix).\n");
    exit(3);
}
Notification::fake();

$payload = json_decode((string) file_get_contents($payloadPath), true);
if (! is_array($payload)) {
    fwrite(STDERR, "payload is not valid JSON.\n");
    exit(2);
}

try {
    if ($mode === 'provision') {
        echo json_encode(provisionScenario($payload));
    } elseif ($mode === 'mutate') {
        echo json_encode(mutateState($payload));
    } else {
        fwrite(STDERR, "unknown mode: {$mode}\n");
        exit(2);
    }
} catch (Throwable $e) {
    fwrite(STDERR, 'provision.php '.$mode.' failed: '.$e->getMessage()."\n");
    exit(1);
}

// ---------------------------------------------------------------------------

/**
 * @return array<string, mixed> the Manifest (runner.Manifest JSON shape)
 */
function provisionScenario(array $spec): array
{
    $caseId = (string) ($spec['case_id'] ?? 'case');
    $accounts = [];
    $orgs = [];
    $repos = [];
    $seeds = [];

    // Accounts: CreateNewUser atomically provisions the personal org
    // (profile §2 REQUIRED); markEmailAsVerified makes them login-ready.
    foreach (($spec['accounts'] ?? []) as $accountSpec) {
        $role = (string) ($accountSpec['role'] ?? '');
        if ($role === '') {
            throw new RuntimeException('account spec missing role');
        }
        $email = (string) ($accountSpec['email'] ?? '');
        $password = (string) ($accountSpec['password'] ?? '');
        if ($email === '' || $password === '') {
            throw new RuntimeException("account {$role}: email and password are required");
        }
        $user = app(CreateNewUser::class)->create([
            'name' => (string) ($accountSpec['name'] ?? $role),
            'email' => $email,
            'password' => $password,
            'password_confirmation' => $password,
        ]);
        $user->markEmailAsVerified();
        $accounts[$role] = [
            'role' => $role,
            'user_id' => (int) $user->id,
            'email' => $user->email,
            'personal_org_id' => (string) $user->personalOrganization->id,
        ];
    }

    // Orgs. Shared orgs attach members with pivot roles; a "personal" spec
    // binds to the account's auto-provisioned personal organization.
    foreach (($spec['orgs'] ?? []) as $orgSpec) {
        $ref = (string) ($orgSpec['ref'] ?? '');
        $kind = (string) ($orgSpec['kind'] ?? '');
        if ($ref === '' || ! in_array($kind, ['personal', 'shared'], true)) {
            throw new RuntimeException("org spec {$ref}: ref and kind personal|shared required");
        }
        $members = [];
        if ($kind === 'personal') {
            $memberSpecs = $orgSpec['members'] ?? [];
            if (count($memberSpecs) !== 1) {
                throw new RuntimeException("personal org {$ref}: exactly one member required");
            }
            $acctRole = (string) ($memberSpecs[0]['account'] ?? '');
            if (! isset($accounts[$acctRole])) {
                throw new RuntimeException("personal org {$ref}: unknown account {$acctRole}");
            }
            $orgId = $accounts[$acctRole]['personal_org_id'];
            // (object) casts keep empty maps as {} — Go expects objects,
            // and PHP's [] would decode as a JSON array and fail.
            $orgs[$ref] = [
                'ref' => $ref, 'id' => $orgId, 'kind' => 'personal',
                'members' => (object) [$acctRole => 'owner'],
            ];
            continue;
        }
        $org = Organization::create([
            'name' => (string) ($orgSpec['name'] ?? "Conformance {$ref}"),
            'slug' => ($orgSpec['slug'] ?? '') !== '' ? (string) $orgSpec['slug'] : 'conf-'.strtolower((string) Str::ulid()),
            'kind' => 'shared',
        ]);
        foreach (($orgSpec['members'] ?? []) as $memberSpec) {
            $acctRole = (string) ($memberSpec['account'] ?? '');
            $role = (string) ($memberSpec['role'] ?? 'member');
            if (! isset($accounts[$acctRole])) {
                throw new RuntimeException("org {$ref}: unknown account {$acctRole}");
            }
            if (! in_array($role, ['owner', 'member'], true)) {
                throw new RuntimeException("org {$ref}: bad member role {$role}");
            }
            $org->users()->attach($accounts[$acctRole]['user_id'], ['role' => $role]);
            $members[$acctRole] = $role;
        }
        $orgs[$ref] = ['ref' => $ref, 'id' => (string) $org->id, 'kind' => 'shared', 'members' => (object) $members];
    }

    // Repos. ViaAPI repos are bookkeeping only — the case creates them
    // through the API under test; the adapter MUST NOT (§2.1).
    $repoIds = [];
    foreach (($spec['repos'] ?? []) as $repoSpec) {
        $ref = (string) ($repoSpec['ref'] ?? '');
        $orgRef = (string) ($repoSpec['org'] ?? '');
        if ($ref === '' || $orgRef === '') {
            throw new RuntimeException('repo spec requires ref and org');
        }
        if (! empty($repoSpec['via_api'])) {
            $repos[$ref] = ['ref' => $ref, 'id' => '', 'org' => $orgRef, 'origin' => 'api'];
            continue;
        }
        $orgId = resolveOrgId($orgRef, $orgs, $accounts);
        // Creator: prefer an owner member, else the first member, else any account.
        $creatorId = null;
        foreach (($orgs[$orgRef]['members'] ?? []) as $acctRole => $role) {
            if ($role === 'owner' && isset($accounts[$acctRole])) {
                $creatorId = $accounts[$acctRole]['user_id'];
                break;
            }
        }
        if ($creatorId === null) {
            foreach (array_keys($accounts) as $acctRole) {
                $creatorId = $accounts[$acctRole]['user_id'];
                break;
            }
        }
        if ($creatorId === null) {
            throw new RuntimeException("repo {$ref}: no account available as creator");
        }
        $org = Organization::whereKey($orgId)->firstOrFail();
        $repo = $org->repos()->create([
            'creator_id' => $creatorId,
            'name' => (string) ($repoSpec['name'] ?? "Repo {$ref}"),
            'slug' => ($repoSpec['slug'] ?? '') !== '' ? (string) $repoSpec['slug'] : 'repo-'.strtolower((string) Str::ulid()),
            'creation_key' => (string) Str::uuid(),
            'creation_payload' => [],
        ]);
        $repoIds[$ref] = (string) $repo->id;
        $repos[$ref] = [
            'ref' => $ref, 'id' => (string) $repo->id, 'org' => $orgRef,
            'slug' => (string) $repo->slug, 'origin' => 'adapter',
        ];
    }

    // FeedRows: adapter-seeded repo_changes rows (§2.4, §7). One origin +
    // one source_repo_id per (repo, batch); sequences continue the repo's
    // exchange_sequence so the feed stays contiguous.
    foreach (($spec['feed_rows'] ?? []) as $repoRef => $count) {
        $count = (int) $count;
        $repoId = $repoIds[$repoRef] ?? null;
        if ($repoId === null) {
            throw new RuntimeException("feed_rows: unknown or ViaAPI repo {$repoRef}");
        }
        $installationId = (string) Str::uuid();
        $sourceRepoId = (string) Str::ulid();
        $uploaderId = (int) (DB::table('repos')->where('id', $repoId)->value('creator_id') ?? 0);
        if ($uploaderId === 0) {
            $uploaderId = (int) reset($accounts)['user_id'];
        }
        DB::transaction(function () use ($repoId, $count, $installationId, $sourceRepoId, $uploaderId, &$seeds) {
            DB::table('repo_origins')->insert([
                'repo_id' => $repoId,
                'installation_id' => $installationId,
                'user_id' => $uploaderId,
            ]);
            $repo = Repo::whereKey($repoId)->lockForUpdate()->firstOrFail();
            $sequence = (int) $repo->exchange_sequence;
            for ($i = 0; $i < $count; $i++) {
                $sequence++;
                $groupId = (string) Str::ulid();
                $source = feedSourceJson($installationId, $groupId, $sourceRepoId);
                DB::table('repo_changes')->insert([
                    'repo_id' => $repoId,
                    'sequence' => $sequence,
                    'installation_id' => $installationId,
                    'group_id' => $groupId,
                    'source_repo_id' => $sourceRepoId,
                    'source' => $source,
                    'uploader_id' => $uploaderId,
                    'received_at' => now()->subSeconds($count - $i),
                ]);
            }
            $repo->exchange_sequence = $sequence;
            $repo->save();
        }, 5);
        $seeds[] = ['kind' => 'feed_rows', 'repo' => (string) $repoRef, 'count' => $count, 'installation_id' => $installationId];
    }

    // BlobSeeds: repo_blobs row + storage object written directly, bypassing
    // PUT verification on purpose (§2.4 — they model corruption the server
    // must detect on GET).
    $seedIndex = 0;
    foreach (($spec['blob_seeds'] ?? []) as $blobSeed) {
        $repoRef = (string) ($blobSeed['repo_role'] ?? '');
        $repoId = $repoIds[$repoRef] ?? null;
        if ($repoId === null) {
            throw new RuntimeException("blob_seed: unknown or ViaAPI repo {$repoRef}");
        }
        $variant = (string) ($blobSeed['variant'] ?? '');
        $byteLen = (int) ($blobSeed['byte_len'] ?? 0);
        if (! in_array($variant, ['valid', 'missing_object', 'wrong_bytes', 'oversized', 'short'], true)) {
            throw new RuntimeException("blob_seed {$repoRef}: unknown variant {$variant}");
        }
        if ($byteLen < 1) {
            throw new RuntimeException("blob_seed {$repoRef}: byte_len must be >= 1");
        }
        $provided = strtolower(trim((string) ($blobSeed['digest'] ?? '')));
        if ($provided !== '' && ! preg_match('/^[0-9a-f]{64}$/', $provided)) {
            throw new RuntimeException("blob_seed {$repoRef}: digest must be 64-hex sha256");
        }
        $uploaderId = (int) (DB::table('repos')->where('id', $repoId)->value('creator_id') ?? 0);
        if ($uploaderId === 0) {
            $uploaderId = (int) reset($accounts)['user_id'];
        }

        // Deterministic intended content; the claimed digest defaults to
        // its honest sha256 (realized digests are reported in the manifest).
        $validBytes = conformanceBytes("valid|{$repoId}|{$seedIndex}", $byteLen);
        $claimed = $provided !== '' ? $provided : hash('sha256', $validBytes);
        if ($variant === 'valid' && $provided !== '' && ! hash_equals($provided, hash('sha256', $validBytes))) {
            throw new RuntimeException("blob_seed {$repoRef}: Variant=valid requires digest == sha256 of generated content; leave digest empty to claim the realized digest");
        }

        $storagePath = "blobs/{$repoId}/{$claimed}";
        DB::table('repo_blobs')->insert([
            'repo_id' => $repoId,
            'digest' => $claimed,
            'byte_length' => $byteLen,
            'storage_path' => $storagePath,
            'uploader_id' => $uploaderId,
            'received_at' => now(),
        ]);

        $disk = Storage::disk(config('filesystems.sync_blob_disk'));
        switch ($variant) {
            case 'valid':
                $disk->put($storagePath, $validBytes);
                break;
            case 'wrong_bytes':
                $disk->put($storagePath, conformanceBytes("wrong|{$repoId}|{$seedIndex}", $byteLen));
                break;
            case 'oversized':
                $disk->put($storagePath, $validBytes.conformanceBytes("extra|{$repoId}|{$seedIndex}", 4096));
                break;
            case 'short':
                $disk->put($storagePath, substr($validBytes, 0, max(0, $byteLen - 1)));
                break;
            case 'missing_object':
                // Row only — no stored bytes.
                break;
        }
        $seeds[] = ['kind' => 'blob_seed', 'repo' => $repoRef, 'digest' => $claimed, 'byte_length' => $byteLen];
        $seedIndex++;
    }

    return [
        'origin' => 'adapter',
        // Map fields are (object)-cast so empty collections serialize as
        // {} — the Go Manifest decodes them as maps, not arrays.
        'accounts' => (object) $accounts,
        'orgs' => (object) $orgs,
        'repos' => (object) $repos,
        'seeds' => $seeds,
    ];
}

/**
 * Minimal valid ExperimentSource for an adapter-seeded feed row: Host ==
 * installation_id, single origin action whose Event.ID == group_id ==
 * Correlation, Event.Repo == source_repo_id (the shape the client's feed
 * validation requires, profile §4 J10).
 */
function feedSourceJson(string $installationId, string $groupId, string $sourceRepoId): string
{
    return (string) json_encode([
        'Version' => 1,
        'Host' => $installationId,
        'Actions' => [[
            'Event' => [
                'ID' => $groupId,
                'Type' => 'matter.created',
                'OccurredAt' => gmdate('Y-m-d\TH:i:s\Z'),
                'Actor' => 'human',
                'Causation' => $groupId,
                'Correlation' => $groupId,
                'Repo' => $sourceRepoId,
                'Clone' => '',
                'Worktree' => '',
                'Subject' => (string) Str::ulid(),
                'Payload' => new stdClass,
            ],
            'Baseline' => '',
            'Parent' => '',
            'Ancestors' => null,
        ]],
    ]);
}

/** Deterministic byte string for blob seeds (length $len). */
function conformanceBytes(string $material, int $len): string
{
    $out = '';
    $i = 0;
    while (strlen($out) < $len) {
        $out .= hash('sha256', $material.'|'.$i);
        $i++;
    }

    return substr($out, 0, $len);
}

/** Resolve an org role-ref (shared OrgSpec.Ref or account role → personal org). */
function resolveOrgId(string $orgRef, array $orgs, array $accounts): string
{
    if (isset($orgs[$orgRef]['id'])) {
        return (string) $orgs[$orgRef]['id'];
    }
    if (isset($accounts[$orgRef]['personal_org_id'])) {
        return (string) $accounts[$orgRef]['personal_org_id'];
    }
    throw new RuntimeException("unknown org ref {$orgRef}");
}

// ---------------------------------------------------------------------------
// Mutations (§2.5) — concrete IDs resolved by the Go adapter.
// ---------------------------------------------------------------------------

function mutateState(array $m): array
{
    $kind = (string) ($m['kind'] ?? '');
    switch ($kind) {
        case 'revoke_membership':
        case 'restore_membership':
            $userId = (int) ($m['user_id'] ?? 0);
            $orgId = (string) ($m['org_id'] ?? '');
            $role = (string) ($m['role'] ?? 'member');
            $org = Organization::whereKey($orgId)->lockForUpdate()->firstOrFail();
            $member = $org->users()->whereKey($userId)->first();
            if ($kind === 'revoke_membership') {
                if ($member === null) {
                    throw new RuntimeException("revoke_membership: user {$userId} is not a member of org {$orgId}");
                }
                // Mirror ChangeMembership's last-owner protection.
                if ($member->pivot->role === 'owner'
                    && $org->users()->wherePivot('role', 'owner')->count() === 1) {
                    throw new RuntimeException('revoke_membership: the last owner cannot be removed');
                }
                $org->users()->detach($userId);
            } else {
                if ($member !== null) {
                    $org->users()->updateExistingPivot($userId, ['role' => $role]);
                } else {
                    $org->users()->attach($userId, ['role' => $role]);
                }
            }
            break;

        case 'revoke_origin':
        case 'restore_origin':
            $repoId = (string) ($m['repo_id'] ?? '');
            $installationId = (string) ($m['installation_id'] ?? '');
            if ($installationId === '') {
                throw new RuntimeException("{$kind}: installation_id required");
            }
            $query = DB::table('repo_origins')
                ->where('repo_id', $repoId)
                ->where('installation_id', $installationId);
            $affected = $kind === 'revoke_origin'
                ? $query->whereNull('revoked_at')->update(['revoked_at' => now()])
                : $query->whereNotNull('revoked_at')->update(['revoked_at' => null]);
            if ($affected === 0) {
                throw new RuntimeException("{$kind}: no matching origin row for repo {$repoId} installation {$installationId}");
            }
            break;

        case 'reset_password':
            $userId = (int) ($m['user_id'] ?? 0);
            $password = (string) ($m['password'] ?? '');
            if ($password === '') {
                throw new RuntimeException('reset_password: new password required');
            }
            $affected = DB::table('users')->where('id', $userId)
                ->update(['password' => Hash::make($password), 'updated_at' => now()]);
            if ($affected === 0) {
                throw new RuntimeException("reset_password: unknown user {$userId}");
            }
            break;

        default:
            throw new RuntimeException("unknown mutation kind {$kind}");
    }

    return ['ok' => true, 'kind' => $kind];
}
