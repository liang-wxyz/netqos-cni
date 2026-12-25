#include <linux/bpf.h>
#include <linux/pkt_cls.h>
#include <bpf/bpf_helpers.h>

#define NSEC_PER_SEC    1000000000ULL
#define DROP_HORIZON_NS (2ULL * NSEC_PER_SEC) /* 2s 丢包地平线，防 bufferbloat */

struct qos_cfg {
    __u64 rate_bytes_per_sec; /* 0 = 不限速 */
    __u64 delay_ns;           /* 0 = 不注入额外延迟 */
};

struct qos_state {
    __u64 t_last;
};

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, __u32);
    __type(value, struct qos_cfg);
} qos_cfg_map SEC(".maps");

struct {
    __uint(type, BPF_MAP_TYPE_HASH);
    __uint(max_entries, 1024);
    __type(key, __u32);
    __type(value, struct qos_state);
} qos_state_map SEC(".maps");

SEC("tc")
int tc_netqos_edt(struct __sk_buff *skb)
{
    __u32 ifindex = skb->ifindex;
    struct qos_cfg *cfg = bpf_map_lookup_elem(&qos_cfg_map, &ifindex);
    if (!cfg)
        return TC_ACT_OK;

    __u64 rate = cfg->rate_bytes_per_sec;
    __u64 extra_delay = cfg->delay_ns;
    if (rate == 0 && extra_delay == 0)
        return TC_ACT_OK;

    __u64 now = bpf_ktime_get_ns();
    __u64 t_depart = now;

    if (rate > 0) {
        __u64 pkt_delay = ((__u64)skb->len * NSEC_PER_SEC) / rate;
        struct qos_state *st = bpf_map_lookup_elem(&qos_state_map, &ifindex);
        if (!st) {
            struct qos_state init = { .t_last = now + pkt_delay };
            bpf_map_update_elem(&qos_state_map, &ifindex, &init, BPF_NOEXIST);
        } else {
            __u64 t_last = *(volatile __u64 *)&st->t_last;
            #pragma unroll
            for (int i = 0; i < 4; i++) {
                __u64 t_base = (now > t_last) ? now : t_last;
                if (t_base - now > DROP_HORIZON_NS)
                    return TC_ACT_SHOT;

                __u64 t_next = t_base + pkt_delay;
                __u64 prev = __sync_val_compare_and_swap(&st->t_last, t_last, t_next);
                if (prev == t_last) {
                    t_depart = t_base;
                    break;
                }
                t_last = prev;
                t_depart = t_base;
            }
        }
    }

    t_depart += extra_delay;
    bpf_skb_set_tstamp(skb, t_depart, BPF_SKB_TSTAMP_DELIVERY_MONO);
    return TC_ACT_OK;
}

char __license[] SEC("license") = "GPL";