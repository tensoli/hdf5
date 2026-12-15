#include <hdf5.h>
#include <stdlib.h>

static void check(int ok) {
    if (!ok) exit(1);
}

int main(int argc, char **argv) {
    check(argc == 2);
    hid_t f = H5Fopen(argv[1], H5F_ACC_RDONLY, H5P_DEFAULT);
    hid_t d = H5Dopen2(f, "data", H5P_DEFAULT);
    hid_t a = H5Aopen(d, "example", H5P_DEFAULT);
    hid_t types[] = {H5Dget_type(d), H5Aget_type(a)};
    H5O_info2_t target, actual;
    check(H5Oget_info_by_name3(f, "series", &target, H5O_INFO_BASIC, H5P_DEFAULT) >= 0);
    check(target.rc == 4);
    for (int i = 0; i < 2; i++) {
        int cmp;
        check(H5Tcommitted(types[i]) > 0);
        check(H5Oget_info3(types[i], &actual, H5O_INFO_BASIC) >= 0);
        check(H5Otoken_cmp(f, &actual.token, &target.token, &cmp) >= 0 && !cmp);
        hvl_t value;
        check((i ? H5Aread(a, types[i], &value)
                 : H5Dread(d, types[i], H5S_ALL, H5S_ALL, H5P_DEFAULT, &value)) >= 0);
        check(value.len == 2 && ((int *)value.p)[0] == 7 && ((int *)value.p)[1] == -8);
        H5free_memory(value.p);
        H5Tclose(types[i]);
    }
    H5Aclose(a);
    H5Dclose(d);
    H5Fclose(f);

    hid_t props = H5Pcreate(H5P_FILE_ACCESS);
    check(H5Pset_libver_bounds(props, H5F_LIBVER_V110, H5F_LIBVER_V110) >= 0);
    f = H5Fcreate(argv[1], H5F_ACC_TRUNC, H5P_DEFAULT, props);
    hid_t t = H5Tcopy(H5T_STD_I32LE);
    check(H5Tcommit2(f, "number", t, 0, 0, 0) >= 0);
    hid_t space = H5Screate(H5S_SCALAR);
    d = H5Dcreate2(f, "data", t, space, 0, 0, 0);
    a = H5Acreate2(d, "example", t, space, 0, 0);
    int n = 42;
    check(H5Dwrite(d, H5T_NATIVE_INT, H5S_ALL, H5S_ALL, 0, &n) >= 0);
    check(H5Awrite(a, H5T_NATIVE_INT, &n) >= 0);
    H5Aclose(a);
    H5Dclose(d);
    H5Sclose(space);
    H5Tclose(t);
    H5Pclose(props);
    check(H5Fclose(f) >= 0);
    return 0;
}
