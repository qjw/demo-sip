# 没有Bridge的Docker容器
``` bash
# 启动一个临时容器
$ make test

# 容器内
$ ip addr
2095: eth0@if2096: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default 
    link/ether 02:42:ac:11:00:03 brd ff:ff:ff:ff:ff:ff link-netnsid 0
    inet 172.17.0.3/16 brd 172.17.255.255 scope global eth0
       valid_lft forever preferred_lft forever

# 宿主机
$ ip addr
4: docker0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default 
    link/ether 02:42:09:31:68:b7 brd ff:ff:ff:ff:ff:ff
    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0
       valid_lft forever preferred_lft forever
    inet6 fe80::42:9ff:fe31:68b7/64 scope link 
       valid_lft forever preferred_lft forever
2096: veth4d4ca85@if2095: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue master docker0 state UP group default 
    link/ether 6e:24:5a:47:75:09 brd ff:ff:ff:ff:ff:ff link-netnsid 1
    inet6 fe80::6c24:5aff:fe47:7509/64 scope link 
       valid_lft forever preferred_lft forever
```

- `2095`：当前网络命名空间里 `eth0` 的接口编号，也就是 `ifindex`。
- `eth0`：当前容器内看到的网卡名称。
- `if2096`：这个网卡对端在宿主机网络命名空间中的接口编号。
- `@` 表示它是一个虚拟以太网接口（veth），通常是 Docker 容器网卡的一端。

# Docker机
``` bash
$ ifconfig
eth0: flags=4163<UP,BROADCAST,RUNNING,MULTICAST>  mtu 1500
        inet 172.30.0.100  netmask 255.255.255.0  broadcast 172.30.0.255
        ether 02:42:ac:1e:00:64  txqueuelen 0  (Ethernet)
        RX packets 77  bytes 11906 (11.6 KiB)
        RX errors 0  dropped 0  overruns 0  frame 0
        TX packets 0  bytes 0 (0.0 B)
        TX errors 0  dropped 0 overruns 0  carrier 0  collisions 0

# 默认网关
$ ip route show default
default via 172.30.0.1 dev eth0 

# 所有设备
$ ip addr
1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN group default qlen 1000
    link/loopback 00:00:00:00:00:00 brd 00:00:00:00:00:00
    inet 127.0.0.1/8 scope host lo
       valid_lft forever preferred_lft forever
    inet6 ::1/128 scope host proto kernel_lo 
       valid_lft forever preferred_lft forever
2091: eth0@if2092: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default 
    link/ether 02:42:ac:1e:00:64 brd ff:ff:ff:ff:ff:ff link-netnsid 0
    inet 172.30.0.100/24 brd 172.30.0.255 scope global eth0
       valid_lft forever preferred_lft forever
```

# 宿主机

``` bash
# 数组机器
1: lo: <LOOPBACK,UP,LOWER_UP> mtu 65536 qdisc noqueue state UNKNOWN group default qlen 1000
    link/loopback 00:00:00:00:00:00 brd 00:00:00:00:00:00
    inet 127.0.0.1/8 scope host lo
       valid_lft forever preferred_lft forever
    inet6 ::1/128 scope host noprefixroute 
       valid_lft forever preferred_lft forever
2: wlp1s0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default qlen 1000
    link/ether 08:5b:d6:08:de:78 brd ff:ff:ff:ff:ff:ff
    inet 192.168.10.201/24 brd 192.168.10.255 scope global dynamic noprefixroute wlp1s0
       valid_lft 348679614sec preferred_lft 348679614sec
    inet6 fe80::2735:244c:806f:4842/64 scope link noprefixroute 
       valid_lft forever preferred_lft forever
4: docker0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default 
    link/ether 02:42:09:31:68:b7 brd ff:ff:ff:ff:ff:ff
    inet 172.17.0.1/16 brd 172.17.255.255 scope global docker0
       valid_lft forever preferred_lft forever
    inet6 fe80::42:9ff:fe31:68b7/64 scope link 
       valid_lft forever preferred_lft forever
8: veth763aadf@if7: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue master docker0 state UP group default 
    link/ether c2:7a:48:fc:8f:d4 brd ff:ff:ff:ff:ff:ff link-netnsid 0
    inet6 fe80::c07a:48ff:fefc:8fd4/64 scope link 
       valid_lft forever preferred_lft forever
15: veth0915e2f@if14: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue master docker0 state UP group default 
    link/ether be:5b:70:58:bb:aa brd ff:ff:ff:ff:ff:ff link-netnsid 2
    inet6 fe80::bc5b:70ff:fe58:bbaa/64 scope link 
       valid_lft forever preferred_lft forever
2090: br-ecca3525dd07: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default 
    link/ether 02:42:7d:8c:ca:5f brd ff:ff:ff:ff:ff:ff
    inet 172.30.0.1/24 brd 172.30.0.255 scope global br-ecca3525dd07
       valid_lft forever preferred_lft forever
    inet6 fe80::42:7dff:fe8c:ca5f/64 scope link 
       valid_lft forever preferred_lft forever
2092: veth0c6c7a2@if2091: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue master br-ecca3525dd07 state UP group default 
    link/ether ee:cf:7f:c9:c3:97 brd ff:ff:ff:ff:ff:ff link-netnsid 1
    inet6 fe80::eccf:7fff:fec9:c397/64 scope link 
       valid_lft forever preferred_lft forever
```

+ `2090` 是 Docker 网络的 **网桥接口**，而 `2092` 是接到网桥里的 **veth 子接口**。
  + 这是 Docker 为 `172.30.0.0/24` 网络创建的桥接设备，上面配置了： `172.30.0.1/24`
  + 这个地址是宿主机在该 Docker 网络中的网关地址。
+ `2092` 是容器 `eth0` 在宿主机侧的 veth 一端。它通过这行接到网桥：`master br-ecca3525dd07`

## Docker网络
Docker 的桥接网络通常是：

```
容器 eth0（172.30.0.100/24）
        ↓
veth0c6c7a2（无 IPv4）
        ↓
br-ecca3525dd07（172.30.0.1/24）
        ↓
宿主机网络栈
```

# traceroute测试

``` bash
# TCP
$ traceroute -T -p 443 www.baidu.com
traceroute to www.baidu.com (111.45.11.5), 30 hops max, 60 byte packets
 1  kingqiu (172.30.0.1)  0.398 ms  16.296 ms * # 宿主机Bridge网关
 2  * _gateway (192.168.10.1)  2.227 ms * # 宿主机网关
 3  syn-172-074-000-001.res.spectrum.com (172.74.0.1)  9.686 ms * *
 4  183.233.67.205 (183.233.67.205)  9.440 ms * *
 5  * * *
 6  * * *
 7  120.240.114.6 (120.240.114.6)  13.320 ms  9.835 ms 120.240.114.2 (120.240.114.2)  15.371 ms
 8  * * *
 9  * * *
10  * * *
11  * * *
12  111.45.11.5 (111.45.11.5)  9.711 ms  10.999 ms  13.890 ms

# UDP
$ traceroute -U -p 53 www.baidu.com
traceroute to www.baidu.com (183.240.99.224), 30 hops max, 60 byte packets
 1  kingqiu (172.30.0.1)  0.428 ms  0.385 ms  0.366 ms
 2  _gateway (192.168.10.1)  1.420 ms  1.389 ms  1.361 ms
 3  syn-172-074-000-001.res.spectrum.com (172.74.0.1)  5.770 ms  5.870 ms  5.850 ms
 4  * * *
 5  * * *
 6  120.197.29.26 (120.197.29.26)  13.368 ms  12.758 ms 120.197.29.70 (120.197.29.70)  8.653 ms
 7  120.241.249.6 (120.241.249.6)  11.929 ms 120.241.249.2 (120.241.249.2)  11.824 ms  12.143 ms
 8  * * *
 9  * * *
```

- `-T`：使用 TCP，目标端口为 `443`
- `-U`：使用 UDP，目标端口为 `53`
- 每一跳显示的是路由节点 IP，不是每一跳的端口