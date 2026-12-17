#!/bin/bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

file="/etc/cni/net.d/10-ovn-kubernetes.conf"
if [[ ! -f ${file} ]] ; then
    echo "ERROR: ${file} does not exist"
    exit 1
fi

# Older charts pass no argument and keep the original three-second budget.
socket_timeout_seconds=${1:-3}
curl -sS --max-time "${socket_timeout_seconds}" --unix-socket /var/run/ovn-kubernetes/cni/ovn-cni-server.sock \
    -X POST http://dummy/ > /dev/null 2>/root/err.txt
if [ $? -ne 0 ]; then
    echo "ERROR: ovn-cni-server.sock is not working"
    echo "$(< /root/err.txt)"
    exit 1
fi

exit 0
