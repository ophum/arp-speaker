# arp-speaker

指定したネットワークインターフェース上で ARP Request を待ち受け、VIP 宛の要求に対して
自インターフェースの MAC で ARP Reply を返す ARP スピーカー。
k8s クラスタの Service type LoadBalancer 用 VIP を LAN に公開する用途を想定。

## 動作の仕組み

- `--interface` で指定したインターフェースの AF_PACKET ソケット(ETH_P_ARP)で ARP を受信する
- 受信パケットが ARP Request で、宛先 MAC がブロードキャストまたは自 MAC、かつ
  TargetIP が `--vip` リストに含まれる場合に応答する
- 応答内容: 「TargetIP(VIP) is-at 自インターフェースの MAC」

## ビルドと使い方

```bash
go build -o arp-speaker .
```

| フラグ | 説明 |
|---|---|
| `--interface` | 待ち受けるネットワークインターフェース |
| `--vip` | 応答する VIP(繰り返し指定で複数可) |

```bash
# 生ソケットのため NET_RAW 権限が必要(root または setcap cap_net_raw+ep)
sudo ./arp-speaker --interface eth0 --vip 192.168.11.101
```

## ローカル検証(veth)

同一ホストから直接 arping しても、自ホスト発信フレームは proto 固定ソケットに
届かないため応答しない。別インターフェース(veth ペア)または別ホストから送る。

```bash
sudo ip link add veth0 type veth peer name veth1
sudo ip addr add 192.168.12.2/24 dev veth0
sudo ip addr add 192.168.12.1/24 dev veth1
sudo ip link set veth0 up && sudo ip link set veth1 up

sudo ./arp-speaker --interface veth0 --vip 192.168.11.101 &

arping -I veth1 192.168.11.101
# → Unicast reply from 192.168.11.101 [veth0のMAC] が返れば正常

sudo ip link del veth0
```

## k8s (kind + Calico eBPF) へのデプロイ

kind クラスタ作成、Calico eBPF 導入、ノードの macvlan 参加 DaemonSet デプロイ、
Service `status.loadBalancer.ingress` の手動登録までの手順は
[deploy/README.md](deploy/README.md) を参照。

## WSL2 での注意

WSL2 mirrored ネットワークモードは LAN 発ブロードキャストを WSL に注入しないため、
WSL 上では実 LAN に対する ARP スピーカーとして動作しない(veth によるロジック検証は可能)。
実 LAN での検証・運用は実 Linux または実 NIC を持つ PC 上で行うこと。
