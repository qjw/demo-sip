# 抓包

+ 本地抓包 `sudo tcpdump -i lo -nn -A -s 0 -l 'udp and src 127.0.0.1 and dst 127.0.0.1'`
+ 跨主机 `sudo tcpdump -i any -nn -A -s 0 -l 'udp port 5060 and (host 192.168.101.74 or host 192.168.105.7)'`