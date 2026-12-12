# Nix/Lix Observability Exporter

Linux 上で実際に動いている Nix / Lix のビルドを、実行ホストごとに観測する Exporter です。ビルド要求元のコマンドや CI への組み込みは不要です。SSH 経由のビルドを監視するときは、実行先のビルドサーバーにも導入します。

## NixOS

構成の Flake に入力を追加します。

```nix
inputs.nix-exporter = {
  url = "github:canta-9142/nix-exporter/v0.1.0";
  inputs.nixpkgs.follows = "nixpkgs";
};
```

`nixosSystem` の `modules` に `inputs.nix-exporter.nixosModules.default` を追加し、サービスを有効にします。

```nix
services.nix-exporter = {
  enable = true;
  port = 9110;
};
```

既定の待受先は `127.0.0.1` です。別ホストからスクレイプする場合は、リバースプロキシで `/metrics` を公開するか、`listenAddress` とネットワークのアクセス制限を設定してください。HTTP に認証と TLS は組み込んでいません。詳細 API には derivation 名やハッシュが含まれるため、プロキシでパスごとにアクセスを制御できます。

独自の daemon サービスや委譲構成では、`services.nix-exporter.cgroupRoots` にビルド専用 cgroup の直接の親を指定できます。指定するのは cgroup v2 階層内の絶対パスです。たとえば `/sys/fs/cgroup/system.slice/custom-nix.service` なら `"/system.slice/custom-nix.service"` を指定します。複数の親を指定でき、明示したディレクトリが存在しない場合は収集失敗になります。

### 単独実行・開発

Flake は `x86_64-linux` と `aarch64-linux` の package、check、開発シェルと NixOS Module を公開します。Go の外部ライブラリは不要です。

```bash
nix run . -- --help
nix run . -- --build-users-group nixbld --nix "$(command -v nix)"
nix develop -c go test ./...
nix flake check
```

cgroup 専用の構成で単独実行するには `--cgroup-only` を指定します。親ディレクトリの追加には `--cgroup-root` を使います。NixOS Module は Nix の `build-users-group`、daemon のユーザー、Nix の実行ファイルをサービスに渡します。ビルドユーザーグループが空の場合は、`use-cgroups` が有効か親ディレクトリが明示されている構成で cgroup 専用になります。

## Prometheus と Grafana

Prometheus のスクレイプ先は `/metrics` です。次は Prometheus と Exporter が同じホストにいる場合の例です。

```yaml
scrape_configs:
  - job_name: nix-exporter
    scrape_interval: 5s
    static_configs:
      - targets: ["127.0.0.1:9110"]
```

| メトリクス | 内容 |
| --- | --- |
| `nix_exporter_active_builds` | 対応する観測範囲で確認した実行中のビルド数。確認できた 0 件は `0`、収集に失敗した回はサンプルを省略 |
| `nix_exporter_collection_success` | 最新の観測が正常かつ有効期限内なら `1`、それ以外は `0` |
| `nix_exporter_last_success_timestamp_seconds` | 最後に正常に観測できた Unix 時刻。起動後に成功がなければ `0` |

[Grafana ダッシュボード](grafana/dashboard.json)をインポートし、Prometheus データソースと対象インスタンスを選びます。パッケージにも `share/nix-exporter/grafana/dashboard.json` として含まれます。稼働数と収集状態の表示には追加プラグインが不要です。個別一覧を Grafana のテーブルにする場合は、[Infinity データソース](https://grafana.com/docs/plugins/yesoreyeram-infinity-datasource/latest/configure/)で JSON の `builds` 配列を参照できます。Infinity からのアクセスは Grafana サーバー経由です。プラグインの代わりに JSON API を直接参照することもできます。

## JSON API

```bash
curl -fsS http://127.0.0.1:9110/api/v1/builds
```

正常な観測は HTTP 200 と `status: "ok"` を返します。起動直後、収集に失敗した場合、スナップショットの有効期限が切れた場合は HTTP 503 になり、`status` はそれぞれ `starting`、`unavailable`、`stale` になります。部分失敗時は確認できた項目が `builds` に含まれる場合があります。失敗の詳細はサービスログで確認できます。

`observed_at` は観測時刻、`last_success_at` は最後の正常観測です。各ビルドの `id` はホスト内での識別子、`source` は `cgroup` または `procfs`、`first_seen_at` は Exporter が継続して観測し始めた時刻です。builder を確認できた場合はプロセスの `elapsed_seconds` を返します。Lix の対応する cgroup 名からは `derivation_hash` を取得でき、`--nix` で指定したコマンドでローカル daemon が該当する derivation を解決できた場合は `name` も返します。

## リモートビルドでの動作確認

Exporter を導入したビルダーを、依頼元の [Nix のリモートビルダー設定](https://nix.dev/manual/nix/2.35/advanced-topics/distributed-builds.html)に登録します。検証時は対象ホストだけがビルド先に選ばれるようにし、ビルダーに空き枠を 2 つ確保します。

ビルダー上で、ビルド実行前から以下の表示を開きます。待受先を変更した場合は URL を合わせます。

```bash
watch -n 1 'curl -fsS http://127.0.0.1:9110/metrics | grep -E "^nix_exporter_(active_builds|collection_success) "'
```

依頼元から、約 30 秒実行する検証用ビルドを 2 件送ります。ビルダーが aarch64 の場合は `NIX_EXPORTER_TEST_SYSTEM` を `aarch64-linux` に変更します。

```bash
NIX_EXPORTER_TEST_SYSTEM=x86_64-linux NIX_EXPORTER_TEST_RUN="$(date +%s)-$$" \
  nix build --impure --no-link --max-jobs 0 --expr '
    let
      exporter = builtins.getFlake "github:canta-9142/nix-exporter/v0.1.0";
      pkgs = exporter.inputs.nixpkgs.legacyPackages.${builtins.getEnv "NIX_EXPORTER_TEST_SYSTEM"};
      run = builtins.getEnv "NIX_EXPORTER_TEST_RUN";
    in
      map (n: pkgs.runCommand "exporter-check-${run}-${toString n}" {}
        "sleep 30; touch \"$out\"") [ 1 2 ]
  '
```

他のビルドがなければ、実行先の `nix_exporter_active_builds` が `0 → 2 → 0` と変化し、`nix_exporter_collection_success` は `1` を維持します。実行中に同じホストの `/api/v1/builds` を取得し、異なる ID が 2 件あることを確認します。依頼元にも Exporter があれば、依頼元の稼働数がこの 2 件で増えないことを確認します。Grafana では実行先のインスタンスを選び、スクレイプ間隔が検証用ビルドの実行時間より短い状態で同じ推移を確認します。

## 検出方式と適用範囲

- Lix 2.95.4 の `nix-build@<drv-hash>-<uid>`、upstream Nix 2.35.6 の `nix-build-uid-<uid>` と `nix-build-pid-<pid>-<counter>` を認識します。確認対象は systemd の標準 daemon サービス、socket activation のインスタンス、検出した daemon の cgroup、明示した親ディレクトリです。ビルドの cgroup が `populated=1` の間は、子プロセスが何個でも 1 件です。
- cgroup がない場合は、設定したビルド GID に切り替わった daemon 直下の生存プロセスを検出します。ビルド用グループは Nix/Lix 専用として運用してください。別の親子構造をとるインストール、専用 UID と専用 cgroup のいずれもない単一ユーザー実行、別 PID 名前空間からの監視は対応範囲外です。
- 既定のポーリング間隔は 2 秒です。観測の間に終了した短いビルドは見逃すことがあります。再起動しても実行中のビルドを再検出できますが、初回観測時刻はリセットされます。ビルドの実行時間は builder プロセスの経過時間であり、キュー待ちや出力登録を含みません。
- Module は非 root の専用ユーザーで動作します。ホストの procfs と cgroup が読める必要があります。`hidepid` などにより観測できない場合は収集失敗として扱います。daemon へのアクセスはオプションの名前検索に使い、名前検索に失敗した場合は名前を省略します。
- ビルドの依頼元、キャッシュの利用、フェーズ、キュー、成功・失敗、ログ、トレースはこのバージョンの収集対象外です。`internal-json` 由来のイベントは現在の稼働数に加算されません。
