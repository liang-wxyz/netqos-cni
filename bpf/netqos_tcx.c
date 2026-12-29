//go:build ignore

// 宿主机 veth 的 TCX ingress 处理 Pod 发包。按接口计算 EDT，由出口 fq 排队。
#include <linux/bpf.h>
#include <bpf/bpf_helpers.h>

#define NSEC_PER_SEC    1000000000ULL
#define MAX_CAS_ATTEMPTS 4
#define DROP_HORIZON_NS (2ULL * NSEC_PER_SEC) /* 2s 丢包上限，防 bufferbloat */

struct qos_cfg {
    __u64 rate_bytes_per_sec; /* 0 = 不限速 */
    __u64 delay_ns;           /* 0 = 不注入额外延迟 */
};

struct qos_state {
    __u64 t_last;       // 同一个 ifindex/veth网卡情况下，上一个包放行的时刻+pkt_delay，即当前包能放行的时刻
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

struct qos_stats {
    __u64 cas_failed;   //超过循环上限的包的数量
    __u64 horizon_drops;//超过等待时间的数量
    __u64 tstamp_failed;//写入skb->tstamp失败的数量
};

struct {
    __uint(type, BPF_MAP_TYPE_PERCPU_HASH);
    __uint(max_entries, 1024);
    __type(key, __u32);
    __type(value, struct qos_stats);
} qos_stats_map SEC(".maps");   // 每个 ifindex 对应一组按 CPU 分开的异常计数

// 仅在发生异常时创建统计项。多个 CPU 同时首次写入时，避免覆盖已有计数。
static __always_inline struct qos_stats *get_cpu_stats(__u32 ifindex)
{
    struct qos_stats *stats = bpf_map_lookup_elem(&qos_stats_map, &ifindex);
    if (stats)
        return stats;

    struct qos_stats zero = {};// 如果哈希表里没找到对应的 ifindex，就创建一个新 key
    bpf_map_update_elem(&qos_stats_map, &ifindex, &zero, BPF_NOEXIST);
    // 无论哪个 CPU 创建成功，都重新查当前 CPU 的副本。表满时只跳过计数。
    return bpf_map_lookup_elem(&qos_stats_map, &ifindex);
}

SEC("tcx/ingress")
int tcx_netqos_edt(struct __sk_buff *skb)
{
    __u32 ifindex = skb->ifindex;
    struct qos_cfg *cfg = bpf_map_lookup_elem(&qos_cfg_map, &ifindex);  // 数据包查看map，是否命中
    if (!cfg)
        return TCX_NEXT;   // 无策略，不写 EDT，继续执行后续规则

    __u64 rate = cfg->rate_bytes_per_sec;
    __u64 extra_delay = cfg->delay_ns;
    if (rate == 0 && extra_delay == 0)
        return TCX_NEXT;   // 两项都为零，不写 EDT

    __u64 now = bpf_ktime_get_ns();
    __u64 t_depart = now;

    if (rate > 0) {
        __u64 pkt_delay = ((__u64)skb->len * NSEC_PER_SEC) / rate;  // 一个包发送要占用的纳秒数
        struct qos_state *st = bpf_map_lookup_elem(&qos_state_map, &ifindex);
        if (!st) {
            struct qos_state init = { .t_last = now + pkt_delay };  // 没查到可以放行的时刻，直接放行，更新下一个包的放行时刻为，当前放行时刻+发包占用延迟
            bpf_map_update_elem(&qos_state_map, &ifindex, &init, BPF_NOEXIST);
        } else {
            __u64 t_last = *(volatile __u64 *)&st->t_last;  // 读能发包的时刻

            int i;
            // 多个 CPU 共享同一接口的时间表。冲突时为同一个包重新计算。
            for (i = 0; i < MAX_CAS_ATTEMPTS; i++) {
                __u64 t_base = (now > t_last) ? now : t_last;  // now<时刻还不能发，now>时刻能发
                if (t_base - now > DROP_HORIZON_NS) {  // 等待发出的时间>2秒，直接丢弃（还没算上固定延迟）
                    struct qos_stats *stats = get_cpu_stats(ifindex);
                    if (stats)
                        stats->horizon_drops++;
                    return TCX_DROP;
                }

                __u64 t_next = t_base + pkt_delay;  // 算下个包能放行的时刻 = 当前包放行的时刻 + 发送占用的延迟
                //原子性查prev/&st->t_last的值
                __u64 prev = __sync_val_compare_and_swap(&st->t_last, t_last, t_next);  //先查询t_last和实际的值相同吗，相同表明其他cpu没有修改，表明抢到了
                if (prev == t_last) {   // 检查是否抢到了
                    t_depart = t_base;  // 抢到了，就可以放行了
                    break;
                }
                t_last = prev;  // 被别人抢先了，更新能发包的时刻，重新算
                t_depart = t_base;
            }   // 4 次都没抢到，沿用最后算出的 t_base，本包没记入map，可能导致总速率超过 rate 限制
            if (i == MAX_CAS_ATTEMPTS) {
                struct qos_stats *stats = get_cpu_stats(ifindex);
                if (stats)
                    stats->cas_failed++;
            }
        }
    }

    t_depart += extra_delay;  // 整体再加一段固定延迟，这才是最终的-最早发送时刻（EDT）
    int ret = bpf_skb_set_tstamp(skb, t_depart, BPF_SKB_TSTAMP_DELIVERY_MONO);  // 把发包时刻EDT塞skb->tstamp字段里，修改标志位，等到 ens33的fq再检查
    if (ret != 0) {
        struct qos_stats *stats = get_cpu_stats(ifindex);
        if (stats)
            stats->tstamp_failed++;
    }
    return TCX_NEXT;  // 继续执行后续 TCX 程序和传统 TC 规则
}

char __license[] SEC("license") = "GPL";
