<?php

// Disposable test router: bootstrap the target's real kernel/controllers.
use Illuminate\Contracts\Http\Kernel;
use Illuminate\Database\Events\QueryExecuted;
use Illuminate\Http\Request;
use Illuminate\Support\Facades\DB;

define('LARAVEL_START', microtime(true));
$cloud = getenv('WIP_CONFORMANCE_CLOUD_PATH');
if (file_exists($maintenance = $cloud.'/storage/framework/maintenance.php')) {
    require $maintenance;
}
require $cloud.'/vendor/autoload.php';
$app = require $cloud.'/bootstrap/app.php';
$app->make(Kernel::class)->bootstrap();
if ($app->environment() !== 'testing' || ! str_starts_with(config('database.connections.pgsql.database'), 'wip_conformance_')) {
    throw new RuntimeException('Overlap probes require a disposable conformance database');
}
$request = Request::capture();
if ($request->getPathInfo() === '/up' && getenv('WIP_CONFORMANCE_WORKER_ID') !== false) {
    header('X-Wip-Conformance-Worker: '.getenv('WIP_CONFORMANCE_WORKER_ID'));
}
$id = $request->header('X-Wip-Conformance-Request', '');
$dir = getenv('WIP_CONFORMANCE_PROBE_DIR');
if (preg_match('/^[a-f0-9-]{36}$/D', $id)) {
    DB::select("select set_config('application_name', ?, false)", ['wip-conformance-'.$id]);
    if (file_put_contents($dir.'/'.$id.'.entered', '') === false) {
        throw new RuntimeException('Cannot record request entry');
    }
    DB::listen(function (QueryExecuted $event) use ($dir, $id): void {
        if ($event->connection->transactionLevel() !== 1 || ! is_file($dir.'/'.$id.'.hold')) {
            return;
        }
        $mode = file_get_contents($dir.'/'.$id.'.hold');
        $sql = preg_replace('/\s+/', ' ', strtolower(str_replace('"', '', $event->sql)));
        $match = match ($mode) {
            'publish' => str_starts_with($sql, 'insert into repo_changes '),
            'delete' => str_starts_with($sql, 'delete from repo_changes '),
            'register' => str_starts_with($sql, 'insert into publisher_registrations '),
            'preview' => str_starts_with($sql, 'select count(*) as aggregate from repo_changes '),
            default => false,
        };
        if (! $match) {
            return;
        }
        $pid = DB::selectOne('select pg_backend_pid() as pid')->pid;
        if (file_put_contents($dir.'/'.$id.'.held.tmp', json_encode(['pid' => $pid, 'transaction_level' => 1])) === false
            || ! rename($dir.'/'.$id.'.held.tmp', $dir.'/'.$id.'.held')) {
            throw new RuntimeException('Cannot record transaction hold');
        }
        $deadline = microtime(true) + 30;
        while (microtime(true) < $deadline) {
            clearstatcache(true, $dir.'/'.$id.'.release');
            if (is_file($dir.'/'.$id.'.release')) {
                return;
            }
            usleep(5000);
        }
        throw new RuntimeException('Conformance transaction hold timed out');
    });
}
$app->handleRequest($request);
