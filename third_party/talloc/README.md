# third_party/talloc

Samba talloc，被 proot 依赖（`readelf -d` 里的 `libtalloc.so.2`）。

- 上游：`https://git.samba.org/?p=talloc.git`，版本由 `scripts/build-proot.sh` 的 `TALLOC_REF` 决定。
- 许可：**LGPLv3+**，与主体 Apache-2.0 是独立程序，按各自许可聚合分发（见 `NOTICE`）。
- 构建：静态库 `libtalloc.a`，由 `scripts/build-proot.sh` 用 NDK r28c 交叉编译，**静态链入 proot**，不单独分发。

## 为什么不单独分发 `.so`

`proot` 是唯一的使用者。多一个 `.so` 就多一处部署位置、一处 ABI 匹配、一处权限位需要记得设置。静态链接后，产物只有 proot 一个可执行文件，`readelf -d` 的 `NEEDED` 里只应剩 bionic 系统库。
