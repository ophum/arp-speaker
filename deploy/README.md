# kind (Calico eBPF) + arp-speaker で Service type LoadBalancer を扱う手順

別PC(実 NIC `enp2s0`)上で動かすこと。WSL 上の kind では LAN 発ブロードキャストが
WSL に注入されないため、この手順は使えない。

## 構成

```
LANクライアント ──ARP who-has VIP──> [別PC enp2s0(macvlan親)]
                                        ├─ kind node: eth0(docker bridge: k8s内部通信用)
                                        │             eth1(macvlan, 192.168.11.24x: LAN用)
                                        │    └─ pod arp-speaker(hostNetwork, eth1 で ARP応答)
                                        └─ VIP宛パケット → node → Calico eBPF NAT → pod
```

- kind ノードは Docker コンテナのため、デフォルトの bridge では LAN の L2(ARP)が見えない。
  クラスタ作成後に `docker network connect` で macvlan を eth1 として追加する
  (作成時に macvlan を使うと API server のポート publish ができず失敗するため)。
- Calico eBPF は Service の `status.loadBalancer.ingress` を watch して eBPF NAT に登録する。

## 1. kind クラスタ作成

```bash
kind create cluster --config deploy/kind-config.yaml
kubectl get nodes -o wide   # この時点では NotReady(CNI未導入のため)
```

## 2. Calico eBPF 導入

`deploy/calico/custom-resources.yaml` で `linuxDataplane: BPF` + `kubeProxyManagement: Enabled` を
指定するため、felixconfiguration の手動パッチは不要。operator が kube-proxy を管理し、
eBPF モードでは Calico の eBPF kube-proxy replacement が Service を処理する。
pod CIDR `10.244.0.0/16`(kind デフォルト)向けに調整済み。
`bpfNetworkBootstrap` など新フィールドは Calico v3.30 以降の operator が必要
(古いバージョンでは unknown field エラーになるため、その場合は
`kubectl patch felixconfiguration default ...` + `bpfEnabled: true` 方式に読み替える)。

`disableDefaultCNI: true` のため Calico 導入までノードは NotReady のままになる。

```bash
CALICO_VERSION=v3.33.1
kubectl create -f https://raw.githubusercontent.com/projectcalico/calico/${CALICO_VERSION}/manifests/tigera-operator.yaml
kubectl create -f deploy/calico/custom-resources.yaml

kubectl -n kube-system delete ds kube-proxy --ignore-not-found=true
kubectl wait --for=condition=Ready nodes --all --timeout=300s
kubectl -n calico-system wait --for=condition=Ready pod -l k8s-app=calico-node --timeout=300s

# 動作確認(ClusterIP が eBPF 経由で通ること)
kubectl run net --rm -it --image=busybox --restart=Never -- wget -qO- -T3 https://kubernetes.default
```

## 3. kind ノードを LAN に参加(macvlan)

```bash
# DHCP と衝突しないよう docker 用レンジを限定(例: .240/28)
docker network create -d macvlan \
  --subnet 192.168.11.0/24 --gateway 192.168.11.1 \
  --ip-range 192.168.11.240/28 \
  -o parent=enp2s0 kind-lan

for n in $(docker ps --filter label=io.x-k8s.kind.cluster=arp-speaker --format '{{.Names}}'); do
  docker network connect kind-lan "$n"
done

# eth1 に 192.168.11.24x が付いたことを確認
docker exec arp-speaker-worker ip -br addr
```

## 4. イメージのビルドと kind へのロード

```bash
docker build -t arp-speaker:dev .
kind load docker-image arp-speaker:dev --name arp-speaker
```

## 5. arp-speaker のデプロイ

`deploy/arp-speaker.yaml` の nodeSelector は `arp-speaker-worker` に向いている
(別ノードで動かす場合は `kubectl get nodes` で確認して変更する)。
検証中は 1 ノードに限定する(全ノードで動かすと各ノードが別 MAC で応答し
ARP がフラップするため)。

```bash
kubectl apply -f deploy/arp-speaker.yaml
kubectl -n kube-system get pod -l app=arp-speaker -o wide
kubectl -n kube-system logs -l app=arp-speaker
```

## 6. Service 作成と VIP の手動登録

```bash
kubectl apply -f deploy/nginx.yaml

kubectl patch svc nginx --subresource=status --type=merge \
  -p '{"status":{"loadBalancer":{"ingress":[{"ip":"192.168.11.101"}]}}}'

# eBPF NAT map に VIP が登録されたか確認(数秒待ってから)
kubectl -n calico-system exec ds/calico-node -- calico-bpf nat dump | grep -B1 -A3 192.168.11.101
```

## 7. LAN の別デバイスから検証

```bash
arping -I <iface> 192.168.11.101   # → ノード eth1 の MAC から応答
curl http://192.168.11.101/        # → nginx が応答
```

## 注意点

- VIP(192.168.11.101)は LAN の DHCP レンジと docker の `--ip-range` の両方から外す。
- `status` 登録後の eBPF NAT 反映は数秒かかる。`calico-bpf nat dump` に出ない場合は
  calico-node のログを確認する。macvlan 接続後に calico-node を再起動すると
  eth1 への eBPF プログラム再アタッチが確実になる。
- 現在の main.go は `--vip` 静的指定のため、Service 増減への自動追従は別途
  controller 化(Service watch → VIP 更新)が必要。
- mdlayher/arp の `Dial` はインターフェースに IPv4 があることを要求する
  (macvlan 側で必ず IP を払い出すこと)。
- kube-proxy を削除してから eBPF が有効になるまでの間、ClusterIP が一時的に不通になる。

## 片付け

```bash
kubectl delete -f deploy/nginx.yaml
kubectl delete -f deploy/arp-speaker.yaml
for n in $(docker ps --filter label=io.x-k8s.kind.cluster=arp-speaker --format '{{.Names}}'); do
  docker network disconnect kind-lan "$n"
done
docker network rm kind-lan
kind delete cluster --name arp-speaker
```
