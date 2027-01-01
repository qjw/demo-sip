``` bash
$ make shell1 
$ traceroute -T -p 443 www.baidu.com
traceroute to www.baidu.com (183.240.99.224), 30 hops max, 60 byte packets
 1  2-server2-1.2_local1 (10.10.1.100)  1.344 ms  2.110 ms  2.154 ms
 2  10.10.2.100 (10.10.2.100)  2.183 ms  21.760 ms *
 3  kingqiu (172.30.0.1)  21.886 ms  40.568 ms  40.596 ms
 4  _gateway (192.168.10.1)  1.486 ms * *
 5  syn-172-074-000-001.res.spectrum.com (172.74.0.1)  4.713 ms * *
 6  * * *
 7  * * *
 8  221.179.6.50 (221.179.6.50)  9.927 ms 120.197.29.66 (120.197.29.66)  20.416 ms 120.197.29.62 (120.197.29.62)  30.629 ms
 9  120.241.249.18 (120.241.249.18)  13.234 ms * 120.241.249.6 (120.241.249.6)  10.426 ms
10  * * *
11  * * *
12  * * *
13  * * *
14  183.240.99.224 (183.240.99.224)  10.993 ms *  12.176 ms

$ make shell2
$ traceroute -T -p 443 www.baidu.com
traceroute to www.baidu.com (183.240.99.224), 30 hops max, 60 byte packets
 1  2-server3-1.2_local2 (10.10.2.100)  0.707 ms  1.538 ms  1.595 ms
 2  kingqiu (172.30.0.1)  1.667 ms  18.169 ms *
 3  _gateway (192.168.10.1)  1.327 ms * *
 4  syn-172-074-000-001.res.spectrum.com (172.74.0.1)  4.918 ms * *
 5  * 183.233.67.205 (183.233.67.205)  5.149 ms *
 6  * * *
 7  120.197.29.70 (120.197.29.70)  9.342 ms 120.197.29.66 (120.197.29.66)  11.021 ms 120.197.29.70 (120.197.29.70)  14.609 ms
 8  120.241.249.2 (120.241.249.2)  12.060 ms  11.947 ms 120.241.249.18 (120.241.249.18)  13.035 ms
 9  * * *
10  * * *
11  * * *
12  * * *
13  * 183.240.99.224 (183.240.99.224)  97.435 ms *

$ make shell3
$ traceroute -T -p 443 www.baidu.com
traceroute to www.baidu.com (111.45.11.5), 30 hops max, 60 byte packets
 1  kingqiu (172.30.0.1)  0.085 ms  0.035 ms *
 2  _gateway (192.168.10.1)  1.190 ms * *
 3  * syn-172-074-000-001.res.spectrum.com (172.74.0.1)  4.671 ms *
 4  183.233.67.205 (183.233.67.205)  5.430 ms * *
 5  * * *
 6  * * *
 7  120.240.114.6 (120.240.114.6)  11.103 ms * 120.240.114.2 (120.240.114.2)  12.948 ms
 8  * * *
 9  * * *
10  * * *
11  * * *
12  111.45.11.5 (111.45.11.5)  10.044 ms *  11.831 ms
```

``` bash
# server2
$ traceroute -T -p 443 10.10.1.100
traceroute to 10.10.1.100 (10.10.1.100), 30 hops max, 60 byte packets
 1  2-server2-1.2_local1 (10.10.1.100)  0.689 ms  1.297 ms  1.260 ms
$ traceroute -T -p 443 10.10.2.2
traceroute to 10.10.2.2 (10.10.2.2), 30 hops max, 60 byte packets
 1  10.10.2.2 (10.10.2.2)  0.505 ms  309.993 ms *

# server3
$ traceroute -T -p 443 10.10.2.100
traceroute to 10.10.2.100 (10.10.2.100), 30 hops max, 60 byte packets
 1  2-server2-1.2_local1 (10.10.1.100)  0.732 ms  1.432 ms  1.500 ms
 2  10.10.2.100 (10.10.2.100)  1.547 ms  21.012 ms *
$ traceroute -T -p 443 172.30.0.2
traceroute to 172.30.0.2 (172.30.0.2), 30 hops max, 60 byte packets
 1  2-server2-1.2_local1 (10.10.1.100)  0.717 ms  1.461 ms  1.514 ms
 2  172.30.0.2 (172.30.0.2)  1.577 ms  20.662 ms *

# 宿主机
$ traceroute -T -p 443 172.30.0.1
traceroute to 172.30.0.1 (172.30.0.1), 30 hops max, 60 byte packets
 1  2-server2-1.2_local1 (10.10.1.100)  0.823 ms  1.546 ms  1.607 ms
 2  10.10.2.100 (10.10.2.100)  1.671 ms  20.461 ms *
 3  kingqiu (172.30.0.1)  20.583 ms  39.177 ms  39.156 ms
$ traceroute -T -p 443 192.168.10.1
traceroute to 192.168.10.1 (192.168.10.1), 30 hops max, 60 byte packets
 1  2-server2-1.2_local1 (10.10.1.100)  0.747 ms  1.491 ms  1.551 ms
 2  10.10.2.100 (10.10.2.100)  1.606 ms  21.779 ms *
 3  kingqiu (172.30.0.1)  21.833 ms  39.129 ms  39.159 ms
 4  _gateway (192.168.10.1)  1.220 ms * *
```