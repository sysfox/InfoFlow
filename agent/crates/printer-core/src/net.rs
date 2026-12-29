use std::collections::HashSet;
use std::net::Ipv4Addr;

/// An active, non-loopback local IPv4 network interface.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct Ipv4Interface {
    pub ip: Ipv4Addr,
    pub netmask: Option<Ipv4Addr>,
    pub broadcast: Option<Ipv4Addr>,
}

/// Compute the subnet directed broadcast address (`ip | !netmask`) when `netmask`
/// represents a valid multi-host IPv4 subnet (excluding `/0`, `/31`, and `/32`).
pub fn compute_subnet_broadcast(ip: Ipv4Addr, netmask: Ipv4Addr) -> Option<Ipv4Addr> {
    let mask = u32::from(netmask);
    if mask == 0 || mask >= 0xFFFF_FFFE {
        return None;
    }
    Some(Ipv4Addr::from(u32::from(ip) | !mask))
}

fn interface_priority(ip: Ipv4Addr) -> u8 {
    let [a, b, _, _] = ip.octets();
    if ip.is_private() {
        // RFC 1918 private LAN (192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12) first.
        0
    } else if a == 198 && (b == 18 || b == 19) {
        // RFC 2544 benchmark / common VPN Fake-IP TUN adapters (Clash/Mihomo).
        2
    } else if ip.is_link_local() {
        // APIPA 169.254.0.0/16 (often disconnected/virtual adapters on Windows).
        3
    } else {
        1
    }
}

/// Sort interfaces so real private LAN NICs come before TUN/VPN and link-local adapters,
/// and deduplicate by IPv4 address.
pub fn prioritize_and_dedup(mut list: Vec<Ipv4Interface>) -> Vec<Ipv4Interface> {
    list.retain(|i| !i.ip.is_unspecified() && !i.ip.is_loopback() && !i.ip.is_multicast());
    list.sort_by_key(|i| (interface_priority(i.ip), i.ip));
    let mut seen = HashSet::new();
    list.retain(|i| seen.insert(i.ip));
    list
}

/// Enumerate all active (UP), non-loopback IPv4 interfaces on the local host.
///
/// Interfaces are deduplicated and ordered with RFC 1918 private LAN addresses first,
/// ahead of VPN/TUN (`198.18.0.0/15`) and link-local (`169.254.0.0/16`) adapters.
pub fn local_ipv4_interfaces() -> Vec<Ipv4Interface> {
    prioritize_and_dedup(platform_ipv4_interfaces())
}

#[cfg(unix)]
fn platform_ipv4_interfaces() -> Vec<Ipv4Interface> {
    use std::ptr;

    let mut out = Vec::new();
    let mut ifap: *mut libc::ifaddrs = ptr::null_mut();
    // SAFETY: `getifaddrs` writes a newly allocated linked list pointer into `ifap`.
    if unsafe { libc::getifaddrs(&mut ifap) } != 0 || ifap.is_null() {
        return out;
    }

    let mut cur = ifap;
    while !cur.is_null() {
        // SAFETY: `cur` is a valid node within the list returned by `getifaddrs`.
        let ifa = unsafe { &*cur };
        let flags = ifa.ifa_flags as u32;
        let is_up = (flags & (libc::IFF_UP as u32)) != 0;
        let is_loopback = (flags & (libc::IFF_LOOPBACK as u32)) != 0;

        if is_up && !is_loopback && !ifa.ifa_addr.is_null() {
            // SAFETY: `ifa_addr` is non-null; reading `sa_family` determines sockaddr type.
            let family = unsafe { (*ifa.ifa_addr).sa_family as i32 };
            if family == libc::AF_INET {
                // SAFETY: `sa_family == AF_INET`, so `ifa_addr` points to a `sockaddr_in`.
                let sin = unsafe { &*(ifa.ifa_addr as *const libc::sockaddr_in) };
                let ip = Ipv4Addr::from(sin.sin_addr.s_addr.to_ne_bytes());

                let netmask = if !ifa.ifa_netmask.is_null()
                    && unsafe { (*ifa.ifa_netmask).sa_family as i32 } == libc::AF_INET
                {
                    // SAFETY: `ifa_netmask` has `AF_INET` family.
                    let mask_sin = unsafe { &*(ifa.ifa_netmask as *const libc::sockaddr_in) };
                    Some(Ipv4Addr::from(mask_sin.sin_addr.s_addr.to_ne_bytes()))
                } else {
                    None
                };

                let broadcast = netmask.and_then(|m| compute_subnet_broadcast(ip, m));
                out.push(Ipv4Interface {
                    ip,
                    netmask,
                    broadcast,
                });
            }
        }
        cur = ifa.ifa_next;
    }

    // SAFETY: `ifap` was allocated by `getifaddrs`.
    unsafe { libc::freeifaddrs(ifap) };
    out
}

#[cfg(windows)]
fn platform_ipv4_interfaces() -> Vec<Ipv4Interface> {
    use std::ffi::c_void;
    use std::net::UdpSocket;
    use std::os::windows::io::AsRawSocket;

    const AF_INET: u16 = 2;
    const SIO_GET_INTERFACE_LIST: u32 = 0x4004_747F;
    const IFF_UP: u32 = 0x0000_0001;
    const IFF_LOOPBACK: u32 = 0x0000_0004;

    #[repr(C, align(4))]
    #[derive(Clone, Copy)]
    struct SockAddrGen {
        bytes: [u8; 24],
    }

    impl SockAddrGen {
        const fn zeroed() -> Self {
            Self { bytes: [0u8; 24] }
        }

        fn as_ipv4(&self) -> Option<Ipv4Addr> {
            let family = u16::from_ne_bytes([self.bytes[0], self.bytes[1]]);
            if family == AF_INET {
                Some(Ipv4Addr::new(
                    self.bytes[4],
                    self.bytes[5],
                    self.bytes[6],
                    self.bytes[7],
                ))
            } else {
                None
            }
        }
    }

    #[repr(C)]
    #[derive(Clone, Copy)]
    struct InterfaceInfo {
        ii_flags: u32,
        ii_address: SockAddrGen,
        ii_broadcast_address: SockAddrGen,
        ii_netmask: SockAddrGen,
    }

    impl InterfaceInfo {
        const fn zeroed() -> Self {
            Self {
                ii_flags: 0,
                ii_address: SockAddrGen::zeroed(),
                ii_broadcast_address: SockAddrGen::zeroed(),
                ii_netmask: SockAddrGen::zeroed(),
            }
        }
    }

    #[link(name = "ws2_32")]
    extern "system" {
        fn WSAIoctl(
            s: usize,
            dw_io_control_code: u32,
            lpv_in_buffer: *mut c_void,
            cb_in_buffer: u32,
            lpv_out_buffer: *mut c_void,
            cb_out_buffer: u32,
            lpcb_bytes_returned: *mut u32,
            lp_overlapped: *mut c_void,
            lp_completion_routine: *mut c_void,
        ) -> i32;
    }

    let Ok(sock) = UdpSocket::bind((Ipv4Addr::UNSPECIFIED, 0)) else {
        return Vec::new();
    };

    let mut entries = vec![InterfaceInfo::zeroed(); 128];
    let mut bytes_returned: u32 = 0;

    // SAFETY: `sock` is a valid Winsock UDP socket (WSAStartup initialized by std),
    // and `entries` provides a properly aligned output buffer of `INTERFACE_INFO` structs.
    let rc = unsafe {
        WSAIoctl(
            sock.as_raw_socket() as usize,
            SIO_GET_INTERFACE_LIST,
            std::ptr::null_mut(),
            0,
            entries.as_mut_ptr() as *mut c_void,
            (entries.len() * std::mem::size_of::<InterfaceInfo>()) as u32,
            &mut bytes_returned,
            std::ptr::null_mut(),
            std::ptr::null_mut(),
        )
    };
    if rc != 0 {
        return Vec::new();
    }

    let count = (bytes_returned as usize) / std::mem::size_of::<InterfaceInfo>();
    let mut out = Vec::new();
    for info in &entries[..count.min(entries.len())] {
        let is_up = (info.ii_flags & IFF_UP) != 0;
        let is_loopback = (info.ii_flags & IFF_LOOPBACK) != 0;
        if !is_up || is_loopback {
            continue;
        }
        if let Some(ip) = info.ii_address.as_ipv4() {
            let netmask = info.ii_netmask.as_ipv4();
            let broadcast = netmask
                .and_then(|m| compute_subnet_broadcast(ip, m))
                .or_else(|| {
                    info.ii_broadcast_address
                        .as_ipv4()
                        .filter(|b| !b.is_unspecified() && *b != Ipv4Addr::BROADCAST)
                });
            out.push(Ipv4Interface {
                ip,
                netmask,
                broadcast,
            });
        }
    }
    out
}

#[cfg(not(any(unix, windows)))]
fn platform_ipv4_interfaces() -> Vec<Ipv4Interface> {
    Vec::new()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn computes_subnet_broadcast_correctly() {
        assert_eq!(
            compute_subnet_broadcast(Ipv4Addr::new(192, 168, 31, 50), Ipv4Addr::new(255, 255, 255, 0)),
            Some(Ipv4Addr::new(192, 168, 31, 255))
        );
        assert_eq!(
            compute_subnet_broadcast(Ipv4Addr::new(172, 28, 128, 1), Ipv4Addr::new(255, 255, 240, 0)),
            Some(Ipv4Addr::new(172, 28, 143, 255))
        );
        assert_eq!(
            compute_subnet_broadcast(Ipv4Addr::new(10, 0, 0, 1), Ipv4Addr::new(255, 255, 255, 255)),
            None
        );
        assert_eq!(
            compute_subnet_broadcast(Ipv4Addr::new(10, 0, 0, 1), Ipv4Addr::new(0, 0, 0, 0)),
            None
        );
    }

    #[test]
    fn prioritizes_private_lan_before_tun_and_link_local() {
        let input = vec![
            Ipv4Interface {
                ip: Ipv4Addr::new(127, 0, 0, 1),
                netmask: None,
                broadcast: None,
            },
            Ipv4Interface {
                ip: Ipv4Addr::new(169, 254, 90, 38),
                netmask: Some(Ipv4Addr::new(255, 255, 0, 0)),
                broadcast: Some(Ipv4Addr::new(169, 254, 255, 255)),
            },
            Ipv4Interface {
                ip: Ipv4Addr::new(198, 18, 0, 1),
                netmask: Some(Ipv4Addr::new(255, 255, 255, 252)),
                broadcast: Some(Ipv4Addr::new(198, 18, 0, 3)),
            },
            Ipv4Interface {
                ip: Ipv4Addr::new(192, 168, 31, 50),
                netmask: Some(Ipv4Addr::new(255, 255, 255, 0)),
                broadcast: Some(Ipv4Addr::new(192, 168, 31, 255)),
            },
            Ipv4Interface {
                ip: Ipv4Addr::new(192, 168, 31, 50),
                netmask: Some(Ipv4Addr::new(255, 255, 255, 0)),
                broadcast: Some(Ipv4Addr::new(192, 168, 31, 255)),
            },
        ];
        let sorted = prioritize_and_dedup(input);
        let ips: Vec<Ipv4Addr> = sorted.into_iter().map(|i| i.ip).collect();
        assert_eq!(
            ips,
            vec![
                Ipv4Addr::new(192, 168, 31, 50),
                Ipv4Addr::new(198, 18, 0, 1),
                Ipv4Addr::new(169, 254, 90, 38),
            ]
        );
    }

    #[test]
    fn enumerates_local_interfaces_without_loopback() {
        let ifaces = local_ipv4_interfaces();
        for iface in &ifaces {
            assert!(!iface.ip.is_loopback());
            assert!(!iface.ip.is_unspecified());
        }
    }
}
