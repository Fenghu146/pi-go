# third_party/talloc

Samba talloc，被 proot 依赖（`readelf -d` 里的 `libtalloc.so.2`）。

- 上游：`https://git.samba.org/?p=talloc.git`，版本由 `scripts/build-proot.sh` 的 `TALLOC_REF` 决定。
- 许可：**LGPLv3+**，与主体 Apache-2.0 是独立程序，按各自许可聚合分发（见 `NOTICE`）。
- 构建：静态库 `libtalloc.a`，由 `scripts/build-proot.sh` 用 NDK r28c 交叉编译，**静态链入 proot**，不单独分发。

## 为什么不复用上游 configure

上游 `talloc` 的 configure 用 `AC_RUN_IFELSE` 判定大文件支持（LFS）。交叉编译到 Android 时这些检查**无法运行**，configure 会把"跑不起来"解读成"平台不支持大文件"，并报出：

```
Samba requires large file support, but not available on this platform: sizeof(off_t) < 8
```

而 **arm64 的 bionic 上 `off_t` 恒为 64 位**（LP64），`sizeof(off_t)` 不可能小于 8。所以这句话在字面上就是假的：它不是测出来的结论，而是运行测试失败时的通用兜底文案。

实践也印证了这一点：给 waf 传 `--cross-answers` 之后，`getconf LFS_CFLAGS`、`large file support`、`-D_FILE_OFFSET_BITS=64`、`-D_LARGE_FILES` 四项探测结果**一字未变**，说明 answers 没被采纳，这些检查仍按"运行失败"判定。

因此**不复用上游 configure**，改用 termux-packages 的交叉编译配方（它们已经处理掉这些 `AC_RUN_IFELSE`）。照搬，不做"改进"。

## 为什么不单独分发 `.so`

`proot` 是唯一的使用者。多一个 `.so` 就多一处部署位置、一处 ABI 匹配、一处权限位需要记得设置。静态链接后，产物只有 proot 一个可执行文件，`readelf -d` 的 `NEEDED` 里只应剩 bionic 系统库。
