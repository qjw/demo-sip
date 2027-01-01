FROM ccr.ccs.tencentyun.com/kingqiu/debian:trixie

ENV DEBIAN_SOURCE=http://mirrors.163.com
RUN sed -i \
    -e "s|http://deb.debian.org|${DEBIAN_SOURCE}|g" \
    -e "s|https://deb.debian.org|${DEBIAN_SOURCE}|g" \
    /etc/apt/sources.list.d/debian.sources
RUN apt-get update && apt-get install -y --no-install-recommends \
    iputils-ping net-tools iproute2 iptables traceroute \
    curl netcat-openbsd bind9-dnsutils tcpdump \
    tree bash-completion openssh-client procps \
    && apt-get purge -y --auto-remove \
    && apt-get clean \
    && rm -rf /var/lib/apt/lists/*