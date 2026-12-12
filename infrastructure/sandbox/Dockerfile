# syntax=docker/dockerfile:1
# Imagem onde rodam os comandos dos agentes (ferramenta shell_exec).
# O runner sobe um contêiner descartável desta imagem por comando, com
# usuário 1000, rootfs só leitura, sem capabilities e sem rede por padrão.
FROM debian:trixie-slim

RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      bash ca-certificates coreutils curl file findutils git grep jq less \
      nodejs npm procps python3 python3-pip python3-venv sed tree unzip zip \
 && rm -rf /var/lib/apt/lists/* \
 && useradd --uid 1000 --create-home --home-dir /home/agent --shell /bin/bash agent \
 && mkdir /workspace && chown agent:agent /workspace

USER 1000:1000
WORKDIR /workspace
ENV HOME=/tmp LANG=C.UTF-8 PYTHONDONTWRITEBYTECODE=1
CMD ["bash"]
