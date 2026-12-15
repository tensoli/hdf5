/* Independent fixture producer only. Build with h5cc and pass a fresh path. */
#include <hdf5.h>
#include <stdint.h>
#include <stdlib.h>

static hid_t check(hid_t result) {
    if (result < 0) exit(1);
    return result;
}

int main(int argc, char **argv) {
    if (argc != 2) return 1;
    hid_t options = check(H5Pcreate(H5P_FILE_ACCESS));
    check(H5Pset_libver_bounds(options, H5F_LIBVER_V110, H5F_LIBVER_V110));
    hid_t f = check(H5Fcreate(argv[1], H5F_ACC_EXCL, H5P_DEFAULT, options));
    hid_t file_type = check(H5Tvlen_create(H5T_STD_I32BE));
    hid_t mem_type = check(H5Tvlen_create(H5T_NATIVE_INT32));
    int32_t data[] = {7, -8, 9, 42};
    hvl_t seq[] = {{3, data}, {0, NULL}, {1, data + 3}};
    hsize_t count = 3;
    hid_t space = check(H5Screate_simple(1, &count, NULL));
    hid_t d = check(H5Dcreate2(f, "events", file_type, space, 0, 0, 0));
    check(H5Dwrite(d, mem_type, H5S_ALL, H5S_ALL, 0, seq));
    hid_t a = check(H5Acreate2(d, "example", file_type, space, 0, 0));
    check(H5Awrite(a, mem_type, seq));
    check(H5Aclose(a));
    check(H5Dclose(d));
    hid_t outer = check(H5Tvlen_create(file_type));
    hid_t nested = check(H5Tvlen_create(mem_type));
    hvl_t groups[] = {{3, seq}, {1, seq + 2}, {0, NULL}};
    d = check(H5Dcreate2(f, "groups", outer, space, 0, 0, 0));
    check(H5Dwrite(d, nested, H5S_ALL, H5S_ALL, 0, groups));
    check(H5Dclose(d));
    check(H5Sclose(space));
    check(H5Tclose(nested));
    check(H5Tclose(outer));
    check(H5Tclose(mem_type));
    check(H5Tclose(file_type));
    check(H5Fclose(f));
    check(H5Pclose(options));
    return 0;
}
